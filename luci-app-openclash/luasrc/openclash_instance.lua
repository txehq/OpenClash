-- OpenClash multi-instance support (TXE-12019, docs/multi-instance.md).
--
-- Instance 1 keeps every upstream name: UCI package "openclash", home /etc/openclash,
-- init script /etc/init.d/openclash. Instance N (from 2) uses "openclash_N",
-- /etc/openclash_N and /etc/init.d/openclash_N. LuCI selects the instance with the
-- "oc_instance" cookie; bind() exports it as OC_INSTANCE for every command a page runs.
-- The uhttpd Lua state lives across requests: nothing here caches the selection.

local nfs = require "nixio.fs"
local nixio = require "nixio"

local M = {}

-- Instances 1..MAX have fixed ports, marks, route tables and fake-ip ranges. Those from FIRST up
-- to the configured limit (settings()) get theirs from their own blocks (TXE-13739), written
-- into their UCI file when they are added, so a later change of the settings renumbers nothing.
M.MAX = 9
M.FIRST = M.MAX + 1
M.HARD_MAX = 264 -- the same number is in oc_instance_valid of instance.sh
M.SETTINGS = "openclash_instances"
M.PORT_STEP = 10
M.COOKIE = "oc_instance"
M.PORT_KEYS = { "proxy_port", "tproxy_port", "mixed_port", "socks_port", "http_port", "dns_port", "cn_port" }

local function num(n)
	n = tonumber(n)
	if n and n >= 1 and n <= M.HARD_MAX and n == math.floor(n) then
		return n
	end
	return nil
end

function M.sfx(n)
	n = num(n) or 1
	return n == 1 and "" or ("_" .. n)
end

function M.pkg(n)
	if n == nil then n = M.current() end
	return "openclash" .. M.sfx(n)
end

function M.etc(n)
	if n == nil then n = M.current() end
	return "/etc/openclash" .. M.sfx(n)
end

function M.init(n)
	if n == nil then n = M.current() end
	return "/etc/init.d/openclash" .. M.sfx(n)
end

function M.service(n)
	if n == nil then n = M.current() end
	return "openclash" .. M.sfx(n)
end

-- "/tmp/openclash" for instance 1, "/tmp/openclash_N" for N; callers append the rest.
function M.tmp(n)
	if n == nil then n = M.current() end
	return "/tmp/openclash" .. M.sfx(n)
end

function M.log_file(n)
	return M.tmp(n) .. ".log"
end

function M.start_log(n)
	return M.tmp(n) .. "_start.log"
end

---------------------------------------------------------------------------------------
-- Processes of one instance. A global "pidof clash" or "kill every *clash*" would see or
-- stop every instance; these match the instance instead.

local function read_file(path)
	local f = io.open(path, "rb")
	if not f then return nil end
	local s = f:read("*a")
	f:close()
	return s
end

local function proc_pids()
	local out = {}
	local it = nfs.dir("/proc")
	if not it then return out end
	for e in it do
		if e:match("^%d+$") then out[#out + 1] = tonumber(e) end
	end
	return out
end

-- pids of the core of instance n: the clash process started with "-d <its home> -f"
function M.core_pids(n)
	n = num(n) or M.current()
	local home, pids = M.etc(n), {}
	for _, pid in ipairs(proc_pids()) do
		if (read_file("/proc/" .. pid .. "/comm") or ""):match("^clash%s*$") then
			local args = (read_file("/proc/" .. pid .. "/cmdline") or ""):gsub("%z", " ")
			if args:find(" -d " .. home .. " -f ", 1, true) then pids[#pids + 1] = pid end
		end
	end
	return pids
end

function M.core_running(n)
	return #M.core_pids(n) > 0
end

-- the instance a process belongs to: its OC_INSTANCE (every init run, helper and core of
-- instance N carries it); without one, an "_N" home, temp file or init script on its
-- command line; otherwise 1, as every process of a single-instance upstream install
function M.pid_instance(pid)
	local env = read_file("/proc/" .. pid .. "/environ")
	if not env then return nil end
	local n = num(("\0" .. env):match("%zOC_INSTANCE=(%d+)%z"))
	if n then return n end
	local args = (read_file("/proc/" .. pid .. "/cmdline") or ""):gsub("%z", " ")
	n = num(args:match("/etc/openclash_(%d+)[/ ]") or args:match("/etc/openclash_(%d+)$")
		or args:match("/tmp/openclash_(%d+)") or args:match("/tmp/yaml_(%d+)_")
		or args:match("/etc/init%.d/openclash_(%d+)"))
	return n or 1
end

function M.exists(n)
	n = num(n)
	if not n then return false end
	if n == 1 then return true end
	return nfs.access("/etc/config/openclash_" .. n) and true or false
end

-- every instance that exists, also one above the limit: it can still be stopped and removed
function M.list()
	local out = { 1 }
	for e in nfs.dir("/etc/config") or function() end do
		local n = num(e:match("^openclash_([1-9]%d*)$"))
		if n and n > 1 then out[#out + 1] = n end
	end
	table.sort(out)
	return out
end

-- the smallest free number up to max, without max up to the instance limit
function M.next_free(max)
	for n = 2, max or M.settings().limit do
		if not M.exists(n) then
			return n
		end
	end
	return nil
end

-- The selected instance: the cookie inside a LuCI request, else OC_INSTANCE, else 1.
function M.current()
	local n
	local ok, http = pcall(require, "luci.http")
	if ok and http and http.getcookie then
		local okc, v = pcall(http.getcookie, M.COOKIE)
		if okc then n = num(v) end
	end
	if not n then
		n = num(os.getenv("OC_INSTANCE"))
	end
	if not n or not M.exists(n) then
		n = 1
	end
	return n
end

-- Exports the selected instance to the commands this request starts; returns it.
function M.bind()
	local n = M.current()
	if nixio.setenv then
		-- the names below are derived again by instance.sh; Ruby and Lua helpers read them
		nixio.setenv("OC_INSTANCE", tostring(n))
		nixio.setenv("OC_UCI", M.pkg(n))
		nixio.setenv("OC_ETC", M.etc(n))
		nixio.setenv("OC_SFX", M.sfx(n))
		nixio.setenv("OC_INSTANCE_LOADED", "")
	end
	return n
end

-- Shell prefix for one command, for callers that must not rely on the process env.
function M.env(n)
	if n == nil then n = M.current() end
	return "OC_INSTANCE=" .. (num(n) or 1) .. " "
end

---------------------------------------------------------------------------------------
-- Validation shared by the init script (openclash_instance.lua check) and the LuCI pages.

local function cursor()
	local ok, uci = pcall(require, "luci.model.uci")
	if ok and uci and uci.cursor then
		return uci.cursor()
	end
	return require("uci").cursor()
end

-- Same lookup order as uci_get_config in uci.sh: the first overwrite section, then config.
local function get(c, n, key)
	local p = M.pkg(n)
	local v
	c:foreach(p, "overwrite", function(s)
		if v == nil and s[key] ~= nil then v = s[key] end
		return false
	end)
	if v == nil then v = c:get(p, "config", key) end
	return v
end

local function get_list(c, n, key)
	local v = c:get(M.pkg(n), "config", key)
	if v == nil then return {} end
	if type(v) == "table" then return v end
	local out = {}
	for w in tostring(v):gmatch("%S+") do out[#out + 1] = w end
	return out
end

-- Address bits of an IPv4/IPv6 CIDR: returns family, bit string, prefix length.
local function cidr_bits(cidr)
	if type(cidr) ~= "string" then return nil end
	local addr, len = cidr:match("^%s*([^/%s]+)/?(%d*)%s*$")
	if not addr then return nil end
	if addr:find(":") then
		local head, tail = addr:match("^(.-)::(.*)$")
		local groups = {}
		local function split(s)
			local t = {}
			if s == nil or s == "" then return t end
			for g in s:gmatch("[^:]+") do t[#t + 1] = g end
			return t
		end
		if head then
			local h, t = split(head), split(tail)
			if #h + #t > 7 then return nil end
			for _, g in ipairs(h) do groups[#groups + 1] = g end
			for _ = 1, 8 - #h - #t do groups[#groups + 1] = "0" end
			for _, g in ipairs(t) do groups[#groups + 1] = g end
		else
			groups = split(addr)
		end
		if #groups ~= 8 then return nil end
		local bits = {}
		for _, g in ipairs(groups) do
			local v = tonumber(g, 16)
			if not v or #g > 4 then return nil end
			for b = 15, 0, -1 do
				bits[#bits + 1] = (math.floor(v / 2 ^ b) % 2 == 1) and "1" or "0"
			end
		end
		len = tonumber(len) or 128
		if len > 128 then return nil end
		return 6, table.concat(bits), len
	end
	local o = { addr:match("^(%d+)%.(%d+)%.(%d+)%.(%d+)$") }
	if #o ~= 4 then return nil end
	local bits = {}
	for _, s in ipairs(o) do
		local v = tonumber(s)
		if v > 255 then return nil end
		for b = 7, 0, -1 do
			bits[#bits + 1] = (math.floor(v / 2 ^ b) % 2 == 1) and "1" or "0"
		end
	end
	len = tonumber(len) or 32
	if len > 32 then return nil end
	return 4, table.concat(bits), len
end

M.cidr_bits = cidr_bits

function M.cidr_valid(cidr)
	return cidr_bits(cidr) ~= nil
end

-- Two CIDRs overlap when they share the first min(len) bits.
function M.cidr_overlap(a, b)
	local fa, ba, la = cidr_bits(a)
	local fb, bb, lb = cidr_bits(b)
	if not fa or not fb or fa ~= fb then return false end
	local l = math.min(la, lb)
	return ba:sub(1, l) == bb:sub(1, l)
end

local function fakeip(c, n)
	local v = get(c, n, "fakeip_range")
	if v == nil or v == "" then return "198.18.0.1/16" end
	if v == "0" then return nil end
	return v
end

-- An IPv4 CIDR as its first and last address (numbers) and prefix length.
local function range4(cidr)
	local fam, bits, len = cidr_bits(cidr)
	if fam ~= 4 then return nil end
	local size = 2 ^ (32 - len)
	-- bit by bit: OpenWrt's tonumber(bits, 2) gives 4294967295 for 32 digits
	local lo = 0
	for i = 1, len do
		if bits:sub(i, i) == "1" then lo = lo + 2 ^ (32 - i) end
	end
	return lo, lo + size - 1, len
end

local function ip4(v)
	return string.format("%d.%d.%d.%d", math.floor(v / 16777216), math.floor(v / 65536) % 256,
		math.floor(v / 256) % 256, v % 256)
end

---------------------------------------------------------------------------------------
-- Numbering of the instances from 10 up (TXE-13739, docs/multi-instance.md "Instances above 9"):
-- UCI /etc/config/openclash_instances, section "settings". Without the file the limit is 9.

-- The ports of instances 1..9, a fixed formula.
local function fixed_ports(n)
	local off = 100 * (n - 1)
	return {
		proxy_port = 7892 + off, tproxy_port = 7895 + off, mixed_port = 7893 + off,
		socks_port = 7891 + off, http_port = 7890 + off, dns_port = 7874 + off,
		cn_port = 9090 + off,
	}
end

-- Returns the settings and the errors in them; a value in error is replaced by its default,
-- and plan() refuses to number an instance from 10 up while there is one.
function M.settings(c)
	c = c or cursor()
	local s, errs = {}, {}
	local function raw(key) return c:get(M.SETTINGS, "settings", key) or nil end -- false without the file
	local function int(key, def, lo, hi)
		local v = raw(key)
		local n = def
		if v ~= nil and v ~= "" then
			n = tonumber(v)
			if not n or n ~= math.floor(n) or n < lo or n > hi then
				errs[#errs + 1] = string.format("setting %s is %s, it must be a number from %d to %.0f", key, tostring(v), lo, hi)
				n = def
			end
		end
		s[key] = n
	end
	int("limit", M.MAX, M.MAX, M.HARD_MAX)
	local last = math.max(s.limit - M.FIRST, 0)
	int("port_base", 20000, 1024, 65536 - (last + 1) * M.PORT_STEP)
	int("mark_base", 0x4000, 1, 2147483647 - last)
	int("table_base", 0x4000, 1, 2147483647 - last)
	int("fakeip_prefix", 21, 12, 28)
	local pool = raw("fakeip_pool")
	if type(pool) == "string" then
		local t = {}
		for w in pool:gmatch("%S+") do t[#t + 1] = w end
		pool = t
	end
	if not pool or #pool == 0 then pool = { "198.19.0.0/16" } end
	s.fakeip_pool = {}
	for _, p in ipairs(pool) do
		local lo, _, len = range4(p)
		if lo and len <= s.fakeip_prefix then
			s.fakeip_pool[#s.fakeip_pool + 1] = p
		else
			errs[#errs + 1] = string.format("setting fakeip_pool: %s is not an IPv4 range that holds a /%d", tostring(p), s.fakeip_prefix)
		end
	end
	if s.limit > M.MAX then
		-- the blocks stay clear of the fixed numbers of instances 1..9, configured or not
		local function block(key, step, what, v)
			local hi = s[key] + (last + 1) * step - 1
			if v >= s[key] and v <= hi then
				errs[#errs + 1] = string.format("setting %s: the block %d to %.0f holds %s %d", key, s[key], hi, what, v)
			end
		end
		for n = 1, M.MAX do
			for _, k in ipairs(M.PORT_KEYS) do
				block("port_base", M.PORT_STEP, "the " .. k .. " of instance " .. n .. ",", fixed_ports(n)[k])
			end
			block("mark_base", 1, "the mark of instance " .. n .. ",", 0x161 + n)
			block("table_base", 1, "the route table of instance " .. n .. ",", 0x161 + n)
		end
		for _, t in ipairs({ 253, 254, 255 }) do block("table_base", 1, "the system's route table", t) end
	end
	return s, errs
end

-- fwmark and route table of instance n, as numbers; nil when one from 10 up has none
function M.route_ids(n, c)
	if n <= M.MAX then return 0x161 + n, 0x161 + n end
	c = c or cursor()
	local function id(key)
		local v = tonumber(c:get(M.pkg(n), "config", key) or "")
		return v and v >= 1 and v <= 2147483647 and v == math.floor(v) and v or nil
	end
	return id("instance_fwmark"), id("instance_route_table")
end

-- the fake-ip ranges of every configured instance but n: { lo, hi, instance, range }
local function fakeip_used(c, n)
	local used = {}
	for _, o in ipairs(M.list()) do
		local r = o ~= n and fakeip(c, o)
		local lo, hi = range4(r or nil)
		if lo then used[#used + 1] = { lo, hi, o, r } end
	end
	return used
end

local function first_overlap(used, lo, hi)
	for _, u in ipairs(used) do
		if lo <= u[2] and u[1] <= hi then return u end
	end
	return nil
end

-- the first free range of the pools, as its first address; nil when none is left
local function fakeip_free(s, used)
	local size = 2 ^ (32 - s.fakeip_prefix)
	for _, p in ipairs(s.fakeip_pool) do
		local lo, hi = range4(p)
		local at = lo
		while at + size - 1 <= hi do
			local u = first_overlap(used, at, at + size - 1)
			if not u then return at end
			at = lo + (math.floor((u[2] - lo) / size) + 1) * size
		end
	end
	return nil
end

-- "instance 2 has 198.19.0.1/19, ...": who takes room in the pools
local function fakeip_holders(s, used)
	local out = {}
	for _, u in ipairs(used) do
		for _, p in ipairs(s.fakeip_pool) do
			local lo, hi = range4(p)
			if u[3] <= M.MAX and lo <= u[2] and u[1] <= hi then
				out[#out + 1] = string.format("instance %d has %s", u[3], u[4])
				break
			end
		end
	end
	return #out > 0 and " (" .. table.concat(out, ", ") .. ")" or ""
end

-- Whether the pools hold a range for every instance from 10 up to the limit, next to the ranges
-- instances 1..9 have now: an error, or nil.
function M.pool_error(s, c)
	c = c or cursor()
	local need, size = s.limit - M.MAX, 2 ^ (32 - s.fakeip_prefix)
	local used = {}
	for _, u in ipairs(fakeip_used(c)) do
		if u[3] <= M.MAX then used[#used + 1] = u end
	end
	local holders = fakeip_holders(s, used)
	for i = 1, need do
		local at = fakeip_free(s, used)
		if not at then
			return string.format("fakeip_pool %s has room for %d of the %d instances %d..%d%s; add another range to fakeip_pool",
				table.concat(s.fakeip_pool, " "), i - 1, need, M.FIRST, s.limit, holders)
		end
		used[#used + 1] = { at, at + size - 1, M.HARD_MAX, "" }
	end
	return nil
end

---------------------------------------------------------------------------------------
-- What the router itself uses, for instances from 10 up: a clash with anything live is refused.

local function lines(cmd)
	local out = {}
	local p = io.popen(cmd .. " 2>/dev/null")
	if p then
		for l in p:lines() do out[#out + 1] = l end
		p:close()
	end
	return out
end

-- local ports with a listener (TCP) or an unconnected socket (UDP)
local function live_ports()
	local used = { tcp = {}, udp = {} }
	for _, f in ipairs({ "tcp", "tcp6", "udp", "udp6" }) do
		for l in (read_file("/proc/net/" .. f) or ""):gmatch("[^\n]+") do
			local port, state = l:match("^%s*%d+: %x+:(%x+) %x+:%x+ (%x+)")
			local proto = f:sub(1, 3)
			if port and state == (proto == "udp" and "07" or "0A") then used[proto][tonumber(port, 16)] = true end
		end
	end
	return used
end

local function band(a, b)
	local out, bit = 0, 1
	while a > 0 and b > 0 do
		if a % 2 == 1 and b % 2 == 1 then out = out + bit end
		a, b, bit = math.floor(a / 2), math.floor(b / 2), bit * 2
	end
	return out
end

-- v: port options, fakeip_range, mark and table of the stopped instance n
local UDP_KEYS = { socks_port = true, mixed_port = true, dns_port = true, tproxy_port = true }
local function live_clashes(n, v, err)
	local used = live_ports()
	-- what an existing instance left behind (a crash) is its own; a new one has nothing
	local known = M.exists(n)
	for _, k in ipairs(M.PORT_KEYS) do
		local p = tonumber(v[k])
		if p and (used.tcp[p] or (UDP_KEYS[k] and used.udp[p])) then err("port %d (%s) of instance %d is already in use on this router", p, k, n) end
	end
	for _, fam in ipairs({ "-4", "-6" }) do
		if v.mark and v.table then
			for _, l in ipairs(lines("ip " .. fam .. " -N rule show")) do
				local mark, mask = l:match("fwmark (0?x?%x+)/?(0?x?%x*)")
				local to = tonumber(l:match("lookup (%d+)") or "")
				mark, mask = tonumber(mark or ""), tonumber(mask or "") or 4294967295
				local mine = known and mark == v.mark and to == v.table
				-- an inverted rule ("not fwmark", as WireGuard tools add) matches nearly every mark and
				-- stands behind the instance's own rule: no clash
				if mark and not mine and not l:find("not ", 1, true) and band(v.mark, mask) == band(mark, mask) then
					err("mark 0x%x of instance %d is already used by the routing rule \"%s\"", v.mark, n, (l:gsub("%s+", " ")))
				elseif to == v.table and not mine then
					err("route table %d of instance %d is already used by the routing rule \"%s\"", v.table, n, (l:gsub("%s+", " ")))
				end
			end
			for _, l in ipairs(lines("ip " .. fam .. " -N route show table " .. string.format("%.0f", v.table))) do
				-- with -N, "ip" prints a route's type as its number: 2 is local, 9 is throw
				if not (known and (l:find("^local default dev lo") or l:find("^local ::/0 dev lo") or l:find("^2 default dev lo") or l:find("^throw ") or l:find("^9 "))) then
					err("route table %d of instance %d already holds the route \"%s\"", v.table, n, (l:gsub("%s+$", "")))
					break
				end
			end
		end
	end
	if v.fakeip_range then
		for _, l in ipairs(lines("ip -4 -N route show table main")) do
			local dst = l:match("^%d[%d%./]+") or l:match("^%a+ (%d[%d%./]+)")
			if dst and M.cidr_overlap(dst, v.fakeip_range) then
				err("fake-ip range %s of instance %d overlaps the route \"%s\"", v.fakeip_range, n, (l:gsub("%s+$", "")))
			end
		end
	end
end

-- mark and table of instance n against those of instance o
local function id_clashes(n, mark, tab, o, c, err)
	local om, ot = M.route_ids(o, c)
	if mark and mark == om then err("mark 0x%x of instance %d is also used by instance %d", mark, n, o) end
	if tab and tab == ot then err("route table %d of instance %d is also used by instance %d", tab, n, o) end
end

-- The numbers a new instance n gets (also one that is reset), and the errors that refuse it:
-- the limit, the settings, and a clash with a configured instance or with the router. Instances
-- 2..9 keep their fixed numbers and are only checked against the instances from 10 up.
function M.plan(n, c)
	c = c or cursor()
	local errs = {}
	local function err(fmt, ...) errs[#errs + 1] = string.format(fmt, ...) end
	n = num(n)
	if not n or n == 1 then return {}, { "not a number of an extra instance (2.." .. M.HARD_MAX .. ")" } end
	local d, mark, tab
	if n <= M.MAX then
		d = M.defaults(n)
		mark, tab = M.route_ids(n)
	else
		local s, serrs = M.settings(c)
		if n > s.limit then
			table.insert(serrs, 1, string.format("instance %d is above the instance limit %d (%s.settings.limit)", n, s.limit, M.SETTINGS))
		end
		if #serrs > 0 then return {}, serrs end
		local i = n - M.FIRST
		local p = s.port_base + i * M.PORT_STEP
		mark, tab = s.mark_base + i, s.table_base + i
		d = {
			http_port = p, socks_port = p + 1, proxy_port = p + 2, mixed_port = p + 3,
			dns_port = p + 4, tproxy_port = p + 5, cn_port = p + 6,
			instance_fwmark = string.format("0x%x", mark), instance_route_table = string.format("%.0f", tab),
		}
		local used = fakeip_used(c, n)
		-- an instance that is reset keeps its range while it is a free one of the pools
		local lo, hi, len = range4(M.exists(n) and fakeip(c, n) or nil)
		local at
		if lo and len == s.fakeip_prefix and not first_overlap(used, lo, hi) then
			for _, pool in ipairs(s.fakeip_pool) do
				local plo, phi = range4(pool)
				if lo >= plo and hi <= phi then at = lo end
			end
		end
		at = at or fakeip_free(s, used)
		if at then
			d.fakeip_range = ip4(at + 1) .. "/" .. s.fakeip_prefix
		else
			err("no free /%d left in fakeip_pool %s for instance %d%s; add another range to fakeip_pool",
				s.fakeip_prefix, table.concat(s.fakeip_pool, " "), n, fakeip_holders(s, used))
		end
	end
	for _, o in ipairs(M.list()) do
		if o ~= n and (n > M.MAX or o > M.MAX) then
			for _, k in ipairs(M.PORT_KEYS) do
				for _, ok in ipairs(M.PORT_KEYS) do
					if tonumber(get(c, o, ok) or "") == d[k] then
						err("port %d (%s) of instance %d is also used by instance %d (%s)", d[k], k, n, o, ok)
					end
				end
			end
			local of = fakeip(c, o)
			if d.fakeip_range and of and M.cidr_overlap(d.fakeip_range, of) then
				err("fake-ip range %s of instance %d overlaps %s of instance %d", d.fakeip_range, n, of, o)
			end
			id_clashes(n, mark, tab, o, c, err)
		end
	end
	if n > M.MAX and not M.core_running(n) then
		local v = { mark = mark, table = tab }
		for k, x in pairs(d) do v[k] = x end
		live_clashes(n, v, err)
	end
	return d, errs
end

-- Errors that stop instance n from running next to the other enabled instances.
-- opts.all: compare with every instance, enabled or not (used when saving in LuCI).
-- opts.src: the source CIDRs of instance n to check instead of those in UCI (a form's values).
function M.check(n, opts)
	opts = opts or {}
	n = num(n) or 1
	local c = opts.cursor or cursor()
	local running = opts.running or M.core_running
	local errs = {}
	local function err(fmt, ...)
		errs[#errs + 1] = string.format(fmt, ...)
	end

	local my_src = opts.src or get_list(c, n, "instance_src_cidr")
	for _, cidr in ipairs(my_src) do
		local _, _, len = cidr_bits(cidr)
		if not len then
			err("instance %d: source CIDR %s is not a valid IPv4/IPv6 CIDR", n, cidr)
		elseif n > M.MAX and len < 8 then
			err("instance %d: source CIDR %s is wider than a /8; an instance from %d up never serves every source", n, cidr, M.FIRST)
		end
	end

	local has_fw4 = nfs.access("/sbin/fw4") or nfs.access("/usr/sbin/fw4")
	if #my_src > 0 and not has_fw4 then
		err("instance %d: source CIDRs need firewall4 (nftables), this router uses iptables", n)
	end

	if n ~= 1 then
		local fw4 = nfs.access("/sbin/fw4") or nfs.access("/usr/sbin/fw4")
		if not fw4 then
			err("instance %d: extra instances need firewall4 (nftables), this router uses iptables", n)
		end
		local mode = get(c, n, "en_mode") or ""
		local v6 = get(c, n, "ipv6_enable") == "1" and (get(c, n, "ipv6_mode") or "0") or "0"
		if mode:find("tun") or mode:find("mix") or v6 == "2" or v6 == "3" then
			err("instance %d: TUN and mix modes use the one utun device, only instance 1 may use them", n)
		end
	end

	-- an instance from 10 up (TXE-13739): within the limit, never without source CIDRs, with its
	-- own mark and route table
	local my_mark, my_table = M.route_ids(n, c)
	if n > M.MAX then
		local s, serrs = M.settings(c)
		if n > s.limit then
			err("instance %d is above the instance limit %d (%s.settings.limit)", n, s.limit, M.SETTINGS)
			for _, e in ipairs(serrs) do err("%s", e) end
		end
		if #my_src == 0 then
			err("instance %d has no source CIDRs; only instance 1 may serve every source", n)
		end
		if get(c, n, "enable_redirect_dns") == "1" then
			err("instance %d: enable_redirect_dns is 1 (dnsmasq); an instance from %d up never changes dnsmasq, use 2 or 0", n, M.FIRST)
		end
		if not my_mark then err("instance %d: option instance_fwmark is missing or not a mark", n) end
		if not my_table then err("instance %d: option instance_route_table is missing or not a route table", n) end
	end

	local my_ports = {}
	for _, k in ipairs(M.PORT_KEYS) do
		local p = get(c, n, k)
		if p and p ~= "" and p ~= "0" then
			if my_ports[p] then
				err("instance %d: port %s is set for both %s and %s", n, p, my_ports[p], k)
			end
			my_ports[p] = my_ports[p] or k
		end
	end

	local my_fake = fakeip(c, n)
	local my_dnsmasq = get(c, n, "enable_redirect_dns") == "1"
	local my_self = (get(c, n, "router_self_proxy") or "1") == "1"

	if n > M.MAX then
		for _, k in ipairs(M.PORT_KEYS) do
			local p = tonumber(get(c, n, k) or "")
			if not p or p < 1 or p > 65535 or p ~= math.floor(p) then
				err("instance %d: option %s is missing or not a port", n, k)
			end
		end
		if my_fake and not range4(my_fake) then err("instance %d: fake-ip range %s is not an IPv4 range", n, my_fake) end
		if not running(n) then
			local v = { mark = my_mark, table = my_table, fakeip_range = my_fake }
			for p, k in pairs(my_ports) do v[k] = p end
			live_clashes(n, v, err)
		end
	end

	for _, o in ipairs(M.list()) do
		if o ~= n and (opts.all or get(c, o, "enable") == "1" or ((n > M.MAX or o > M.MAX) and running(o))) then
			local other_src = get_list(c, o, "instance_src_cidr")
			-- instance 1 may serve every source next to instances with source CIDRs: it then
			-- serves every source except theirs (exclusion set, ranges.sh)
			-- an instance 2..9 with an empty list is refused by its own check; it stands in the
			-- way of another instance only when its core runs (it started before the rule)
			local o_blocks = opts.all or running(o)
			if (n > M.MAX and #my_src == 0) or (o > M.MAX and #other_src == 0) then
				-- reported above for n; an instance from 10 up without a list serves no source,
				-- so it is in no one's way
			elseif #my_src == 0 and #other_src == 0 and (n ~= 1 or o_blocks) then
				err("instances %d and %d both serve every source; set the source CIDRs of instance %d",
					n, o, n == 1 and o or n)
			elseif #my_src == 0 and n ~= 1 then
				err("instance %d serves every source but instance %d is %s; only instance 1 may serve every source, set the source CIDRs of instance %d",
					n, o, opts.all and "configured" or "enabled", n)
			elseif #other_src == 0 and o ~= 1 and #my_src > 0 and o_blocks then
				err("instance %d serves every source (no source CIDRs set), so instance %d cannot run next to it; only instance 1 may serve every source", o, n)
			elseif #my_src > 0 and #other_src > 0 then
				for _, a in ipairs(my_src) do
					for _, b in ipairs(other_src) do
						if M.cidr_overlap(a, b) then
							err("source CIDR %s of instance %d overlaps %s of instance %d", a, n, b, o)
						end
					end
				end
			end
			for _, k in ipairs(M.PORT_KEYS) do
				local p = get(c, o, k)
				if p and p ~= "" and p ~= "0" and my_ports[p] then
					err("port %s (%s) of instance %d is also used by instance %d (%s)", p, my_ports[p], n, o, k)
				end
			end
			local of = fakeip(c, o)
			if my_fake and of and M.cidr_overlap(my_fake, of) then
				err("fake-ip range %s of instance %d overlaps %s of instance %d", my_fake, n, of, o)
			end
			if n > M.MAX or o > M.MAX then id_clashes(n, my_mark, my_table, o, c, err) end
			if my_dnsmasq and get(c, o, "enable_redirect_dns") == "1" then
				err("instances %d and %d both use dnsmasq DNS redirect; dnsmasq is shared, only one instance may", n, o)
			end
			if my_self and (get(c, o, "router_self_proxy") or "1") == "1" then
				err("instances %d and %d both proxy the router's own traffic (router_self_proxy); only one instance may", n, o)
			end
		end
	end
	return errs
end

-- a cursor for reading that loads each package once: every get of LuCI's is a call to rpcd
local function snapshot(c)
	local pkgs = {}
	local function load(p)
		if not pkgs[p] then pkgs[p] = c:get_all(p) or {} end
		return pkgs[p]
	end
	return {
		get = function(_, p, sec, opt)
			local t = load(p)[sec]
			return t and t[opt]
		end,
		foreach = function(_, p, typ, fn)
			local secs = {}
			for _, t in pairs(load(p)) do
				if t[".type"] == typ then secs[#secs + 1] = t end
			end
			table.sort(secs, function(x, y) return (x[".index"] or 0) < (y[".index"] or 0) end)
			for _, t in ipairs(secs) do
				if fn(t) == false then return end
			end
		end,
	}
end

-- check() of several instances: reads each configuration and looks for each core once. One by one,
-- 33 instances took 6 s, which every apply-ranges repeats while the others wait (TXE-13739)
function M.check_many(list, all)
	local seen, errs = {}, {}
	local opts = { all = all, cursor = snapshot(cursor()), running = function(n)
		if seen[n] == nil then seen[n] = M.core_running(n) end
		return seen[n]
	end }
	for _, n in ipairs(list) do
		for _, e in ipairs(M.check(n, opts)) do errs[#errs + 1] = e end
	end
	return errs
end

-- The errors about source CIDRs that a start of instance n would report with src as its
-- list, as one message, or nil: the LuCI form refuses the values a start would refuse.
function M.src_errors(n, src, c)
	local out = {}
	for _, e in ipairs(M.check(n, { cursor = c, src = src })) do
		if e:find("source") then out[#out + 1] = e end
	end
	return #out > 0 and table.concat(out, "; ") or nil
end

-- CBI validator for a port option of instance n: refuses a port another instance uses.
function M.port_validator(n, orig)
	return function(self, value, section)
		local c = self.map.uci
		for _, o in ipairs(M.list()) do
			if o ~= n then
				for _, k in ipairs(M.PORT_KEYS) do
					if value and value ~= "" and get(c, o, k) == value then
						return nil, string.format("port %s is already used by instance %d (%s)", value, o, k)
					end
				end
			end
		end
		if orig then return orig(self, value, section) end
		return value
	end
end

-- Default ports and fake-ip range of a new instance n (docs/multi-instance.md); an instance
-- from 10 up gets what plan() gives it.
function M.defaults(n)
	n = num(n) or 2
	if n > M.MAX then return (M.plan(n)) end
	local d = fixed_ports(n)
	-- instance 1 keeps the upstream 198.18.0.1/16; instances 2..9 split 198.19.0.0/16 into
	-- eight /19 (8190 addresses each), one per instance
	if n >= 2 then
		d.fakeip_range = string.format("198.19.%d.1/19", (n - 2) * 32)
	end
	return d
end

return M
