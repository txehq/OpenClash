//go:build linux

package router

import (
	"bytes"
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"syscall"
	"time"
)

// Numbers of linux/netfilter/{nfnetlink,nf_tables,nfnetlink_conntrack}.h.
const (
	netlinkNetfilter = 12
	subsysConntrack  = 1 << 8
	subsysNFT        = 10 << 8
	batchBegin       = 0x10
	batchEnd         = 0x11
	nftGetTable      = subsysNFT | 1
	nftNewElem       = subsysNFT | 12
	nftGetElem       = subsysNFT | 13
	nftDelElem       = subsysNFT | 14
	nftNewObj        = subsysNFT | 18
	ctGet            = subsysConntrack | 1
	ctDelete         = subsysConntrack | 2
	familyINET       = 1 // NFPROTO_INET
	nested           = 0x8000
	byteOrder        = 0x4000
)

// element is one interface in a set of the table.
type element struct{ set, iface string }

func attr(kind int, v []byte) []byte {
	b := make([]byte, 4, 4+len(v)+3)
	binary.NativeEndian.PutUint16(b, uint16(4+len(v)))
	binary.NativeEndian.PutUint16(b[2:], uint16(kind))
	b = append(b, v...)
	for len(b)%4 != 0 {
		b = append(b, 0)
	}
	return b
}

func str(s string) []byte { return append([]byte(s), 0) }

func join(b ...[]byte) []byte {
	var out []byte
	for _, x := range b {
		out = append(out, x...)
	}
	return out
}

// message is a netlink message with an nfgenmsg header.
func message(kind, flags int, seq uint32, family byte, resource uint16, attrs []byte) []byte {
	b := make([]byte, 20, 20+len(attrs))
	binary.NativeEndian.PutUint32(b, uint32(20+len(attrs)))
	binary.NativeEndian.PutUint16(b[4:], uint16(kind))
	binary.NativeEndian.PutUint16(b[6:], uint16(flags|syscall.NLM_F_REQUEST))
	binary.NativeEndian.PutUint32(b[8:], seq)
	b[16] = family
	binary.BigEndian.PutUint16(b[18:], resource)
	return append(b, attrs...)
}

type conn struct{ fd int }

func dial() (*conn, error) {
	fd, err := syscall.Socket(syscall.AF_NETLINK, syscall.SOCK_RAW|syscall.SOCK_CLOEXEC, netlinkNetfilter)
	if err != nil {
		return nil, err
	}
	c := &conn{fd}
	limit := syscall.NsecToTimeval(int64(5 * time.Second))
	for _, o := range []int{syscall.SO_RCVTIMEO, syscall.SO_SNDTIMEO} {
		if err := syscall.SetsockoptTimeval(fd, syscall.SOL_SOCKET, o, &limit); err != nil {
			c.close()
			return nil, err
		}
	}
	_ = syscall.SetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_RCVBUF, 1<<20)
	if err := syscall.Bind(fd, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK}); err != nil {
		c.close()
		return nil, err
	}
	return c, nil
}

func (c *conn) close() { _ = syscall.Close(c.fd) }

func (c *conn) send(b []byte) error {
	return syscall.Sendto(c.fd, b, 0, &syscall.SockaddrNetlink{Family: syscall.AF_NETLINK})
}

// receive calls each for every message until each returns true or an error.
func (c *conn) receive(each func(syscall.NetlinkMessage) (bool, error)) error {
	buf := make([]byte, 1<<16)
	for {
		n, _, err := syscall.Recvfrom(c.fd, buf, 0)
		if errors.Is(err, syscall.EINTR) {
			continue
		}
		if err != nil {
			return err
		}
		msgs, err := syscall.ParseNetlinkMessage(buf[:n])
		if err != nil {
			return err
		}
		for _, m := range msgs {
			if end, err := each(m); end || err != nil {
				return err
			}
		}
	}
}

// answer is the error an NLMSG_ERROR or NLMSG_DONE message carries, nil for an acknowledgement.
func answer(m syscall.NetlinkMessage) error {
	if len(m.Data) < 4 {
		return nil
	}
	if n := int32(binary.NativeEndian.Uint32(m.Data)); n != 0 {
		return syscall.Errno(-n)
	}
	return nil
}

// dump asks for a list. A change during the list makes it incomplete: then it is asked again.
func (c *conn) dump(request func(seq uint32) []byte, each func(data []byte)) error {
	for try := uint32(1); ; try++ {
		if err := c.send(request(try)); err != nil {
			return err
		}
		torn := false
		err := c.receive(func(m syscall.NetlinkMessage) (bool, error) {
			if m.Header.Seq != try {
				return false, nil
			}
			torn = torn || m.Header.Flags&0x10 != 0 // NLM_F_DUMP_INTR
			switch m.Header.Type {
			case syscall.NLMSG_DONE, syscall.NLMSG_ERROR:
				return true, answer(m)
			}
			if len(m.Data) > 4 {
				each(m.Data[4:])
			}
			return false, nil
		})
		if err != nil && !errors.Is(err, syscall.EINTR) {
			return err
		}
		if err == nil && !torn {
			return nil
		}
		if try == 10 {
			return errors.New("the kernel's list changes all the time")
		}
	}
}

func elementMessage(kind, flags int, seq uint32, e element) []byte {
	key := make([]byte, 16) // an interface name fills its whole type
	copy(key, e.iface)
	return message(kind, flags, seq, familyINET, 0, join(
		attr(1, str(table)), attr(2, str(e.set)), // NFTA_SET_ELEM_LIST_TABLE, _SET
		attr(3|nested, attr(1|nested, attr(1|nested, attr(1, key)))))) // _ELEMENTS, LIST_ELEM, SET_ELEM_KEY, DATA_VALUE
}

// writeElements adds, then deletes, in one transaction: all of it happens or nothing.
func writeElements(add, del []element) error {
	var all []func(seq uint32) []byte
	for _, e := range add {
		all = append(all, func(seq uint32) []byte {
			return elementMessage(nftNewElem, syscall.NLM_F_CREATE|syscall.NLM_F_ACK, seq, e)
		})
	}
	for _, e := range del {
		all = append(all, func(seq uint32) []byte { return elementMessage(nftDelElem, syscall.NLM_F_ACK, seq, e) })
	}
	return transact(all)
}

// addNeverOffload makes the object "never-offload" of the table. A connection that had it set has
// the extension of a helper, and the kernel never offloads one that has (nft_flow_offload_eval),
// whoever's rule asks for it. The object is a "ct expectation" that expects nothing: its size is 0,
// which the nft command cannot write.
func addNeverOffload() error {
	return transact([]func(uint32) []byte{func(seq uint32) []byte {
		return message(nftNewObj, syscall.NLM_F_CREATE|syscall.NLM_F_ACK, seq, familyINET, 0, join(
			attr(1, str(table)), attr(2, str(neverOffload)), attr(3, []byte{0, 0, 0, 9}), // NFTA_OBJ_TABLE, _NAME, _TYPE: NFT_OBJECT_CT_EXPECT
			attr(4|nested, join(attr(1, []byte{0, syscall.AF_INET}), attr(2, []byte{syscall.IPPROTO_TCP}), // NFTA_CT_EXPECT_L3PROTO, _L4PROTO
				attr(3, []byte{0, 9}), attr(4, binary.NativeEndian.AppendUint32(nil, 1000)), attr(5, []byte{0}))))) // _DPORT, _TIMEOUT, _SIZE
	}})
}

// transact sends the messages as one transaction. Each must ask for an acknowledgement.
func transact(all []func(seq uint32) []byte) error {
	c, err := dial()
	if err != nil {
		return err
	}
	defer c.close()
	batch := message(batchBegin, 0, 1, 0, subsysNFT>>8, nil)
	seq := uint32(1)
	for _, m := range all {
		seq++
		batch = append(batch, m(seq)...)
	}
	batch = append(batch, message(batchEnd, 0, seq+1, 0, subsysNFT>>8, nil)...)
	if err := c.send(batch); err != nil {
		return err
	}
	left := len(all)
	return c.receive(func(m syscall.NetlinkMessage) (bool, error) {
		if m.Header.Type != syscall.NLMSG_ERROR {
			return false, nil
		}
		if err := answer(m); err != nil {
			return true, err
		}
		left--
		return left == 0, nil
	})
}

// readElements lists the interfaces in a set of the table, also in one whose elements only begin
// with an interface. A table of someone else with our name is no table: ENOENT.
func readElements(set string) (map[string]bool, error) {
	c, err := dial()
	if err != nil {
		return nil, err
	}
	defer c.close()
	if err := c.ownTable(); err != nil {
		return nil, err
	}
	var out map[string]bool
	err = c.dump(func(seq uint32) []byte {
		out = map[string]bool{}
		return message(nftGetElem, syscall.NLM_F_DUMP, seq, familyINET, 0, join(attr(1, str(table)), attr(2, str(set))))
	}, func(data []byte) {
		attrs(attrsOf(data)[3], func(_ int, e []byte) {
			iface, _, _ := strings.Cut(string(attrsOf(attrsOf(e)[1])[1]), "\x00")
			out[iface] = true
		})
	})
	return out, err
}

// ownTable is ENOENT when there is no table with our name and comment.
func (c *conn) ownTable() error {
	const seq = 1 << 20
	if err := c.send(message(nftGetTable, 0, seq, familyINET, 0, attr(1, str(table)))); err != nil { // NFTA_TABLE_NAME
		return err
	}
	return c.receive(func(m syscall.NetlinkMessage) (bool, error) {
		switch {
		case m.Header.Seq != seq:
			return false, nil
		case m.Header.Type == syscall.NLMSG_ERROR:
			return true, cmp.Or(answer(m), error(syscall.ENOENT))
		case len(m.Data) > 4 && bytes.Contains(attrsOf(m.Data[4:])[6], []byte(madeBy)): // NFTA_TABLE_USERDATA has the comment
			return true, nil
		}
		return true, syscall.ENOENT
	})
}

func attrs(b []byte, each func(kind int, v []byte)) {
	for len(b) >= 4 {
		n := int(binary.NativeEndian.Uint16(b))
		if n < 4 || n > len(b) {
			return
		}
		each(int(binary.NativeEndian.Uint16(b[2:]))&^(nested|byteOrder), b[4:n])
		if n = (n + 3) &^ 3; n > len(b) {
			return
		}
		b = b[n:]
	}
}

func attrsOf(b []byte) map[int][]byte {
	out := map[int][]byte{}
	attrs(b, func(k int, v []byte) { out[k] = v })
	return out
}

// flow is a connection the kernel knows: who began it, to where, and which local address and
// port answer it (the same as to where, unless it was redirected).
type flow struct {
	src, dst, to      netip.Addr
	proto             int
	dstPort, port     int
	tuple, id, zoneID []byte
}

func readFlow(data []byte) (flow, bool) {
	a := attrsOf(data)
	var f flow
	side := func(t []byte) (src, dst netip.Addr, proto, sport, dport int) { // CTA_TUPLE_IP, _PROTO
		ip, pr := attrsOf(attrsOf(t)[1]), attrsOf(attrsOf(t)[2])
		src, _ = netip.AddrFromSlice(ip[1])
		dst, _ = netip.AddrFromSlice(ip[2])
		if v := pr[1]; len(v) == 1 {
			proto = int(v[0])
		}
		if v := pr[2]; len(v) == 2 {
			sport = int(binary.BigEndian.Uint16(v))
		}
		if v := pr[3]; len(v) == 2 {
			dport = int(binary.BigEndian.Uint16(v))
		}
		return
	}
	f.src, f.dst, f.proto, _, f.dstPort = side(a[1])
	f.to, _, _, f.port, _ = side(a[2])
	f.tuple, f.id, f.zoneID = a[1], a[12], a[18]
	return f, f.src.IsValid() && f.dst.IsValid()
}

// ending says what is to happen to a connection that the kernel knows.
type ending int

const (
	keep ending = iota
	// once: it is deleted, and then nothing more is asked. The rules in force let its next packet through, by
	// another way perhaps, so the same addresses and ports can be back at once. What is back was judged by these rules.
	once
	// gone: the rules in force let no packet of it through, so it is over only when it is not found again.
	gone
)

// allGone is for connections of which none can come back.
func allGone(which func(flow) bool) func(flow) ending {
	return func(f flow) ending {
		if which(f) {
			return gone
		}
		return keep
	}
}

// endFlows deletes the connections that how names. The rules that refuse them must be in force before.
// Packets of a deleted one belong to nothing: the table refuses them or judges them anew, and the
// hardware or software fast path lets go of it as well.
func endFlows(ctx context.Context, how func(flow) ending) error {
	c, err := dial()
	if err != nil {
		return err
	}
	defer c.close()
	seq := uint32(1000)
	return sweep(ctx, how, func(each func(flow)) error {
		return c.dump(func(seq uint32) []byte {
			each(flow{})
			return message(ctGet, syscall.NLM_F_DUMP, seq, syscall.AF_INET, 0, nil)
		}, func(data []byte) {
			if f, ok := readFlow(data); ok {
				each(f)
			}
		})
	}, func(f flow) error {
		b := attr(1|nested, f.tuple)
		if f.id != nil {
			b = append(b, attr(12, f.id)...)
		}
		if f.zoneID != nil {
			b = append(b, attr(18, f.zoneID)...)
		}
		seq++
		mine := seq
		if err := c.send(message(ctDelete, syscall.NLM_F_ACK, mine, syscall.AF_INET, 0, b)); err != nil {
			return err
		}
		return c.receive(func(m syscall.NetlinkMessage) (bool, error) {
			return m.Header.Type == syscall.NLMSG_ERROR && m.Header.Seq == mine, answerTo(m, mine)
		})
	})
}

// sweep is endFlows without the kernel. list gives each connection, and one without a source whenever it
// begins anew.
//
// Whether one that is to go once has gone is known by the answer to its deletion alone. To look for it again
// says nothing: the kernel makes the id from the addresses, the ports and the place in memory, and a new
// connection of the same device often gets that place at once.
func sweep(ctx context.Context, how func(flow) ending, list func(each func(flow)) error, del func(flow) error) error {
	name := func(f flow) string { return string(f.tuple) + string(f.id) + string(f.zoneID) }
	var busy map[string]bool // to go once, and the kernel could not yet
	for try := 0; ; try++ {
		var found []flow
		ends := map[string]ending{}
		err := list(func(f flow) {
			if !f.src.IsValid() {
				found = nil
				return
			}
			to := how(f)
			if to == keep || to == once && try > 0 && !busy[name(f)] {
				return
			}
			f.tuple, f.id, f.zoneID = clone(f.tuple), clone(f.id), clone(f.zoneID)
			found, ends[name(f)] = append(found, f), to
		})
		if err != nil {
			return fmt.Errorf("list the connections: %w", err)
		}
		if len(found) == 0 {
			return nil
		}
		if try == 20 {
			return fmt.Errorf("%d connections could not be ended", len(found))
		}
		busy = map[string]bool{}
		again := false
		for _, f := range found {
			if err := ctx.Err(); err != nil {
				return err
			}
			// it may have ended by itself, and EBUSY is one the fast path is letting go of
			err := del(f)
			if err != nil && !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.EBUSY) {
				return fmt.Errorf("end a connection: %w", err)
			}
			switch {
			case ends[name(f)] == gone:
				again = true
			case errors.Is(err, syscall.EBUSY):
				busy[name(f)], again = true, true
			}
		}
		if !again {
			return nil
		}
		if try > 0 || len(busy) > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(20 * time.Millisecond):
			}
		}
	}
}

func answerTo(m syscall.NetlinkMessage, seq uint32) error {
	if m.Header.Type != syscall.NLMSG_ERROR || m.Header.Seq != seq {
		return nil
	}
	return answer(m)
}

func clone(b []byte) []byte {
	if b == nil {
		return nil
	}
	return append([]byte{}, b...)
}
