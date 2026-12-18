-- OpenClash multi-instance support (TXE-12019, docs/multi-instance.md).
--
-- Instance 1 keeps every upstream name: UCI package "openclash", home /etc/openclash,
-- init script /etc/init.d/openclash. Instance N (2..9) uses "openclash_N",
-- /etc/openclash_N and /etc/init.d/openclash_N. LuCI selects the instance with the
-- "oc_instance" cookie; bind() exports it as OC_INSTANCE for every command a page runs.
-- The uhttpd Lua state lives across requests: nothing here caches the selection.

local nfs = require "nixio.fs"
local nixio = require "nixio"

local M = {}

M.MAX = 9
M.COOKIE = "oc_instance"
M.PORT_KEYS = { "proxy_port", "tproxy_port", "mixed_port", "socks_port", "http_port", "dns_port", "cn_port" }

local function num(n)
	n = tonumber(n)
	if n and n >= 1 and n <= M.MAX and n == math.floor(n) then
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
	local n = num(("\0" .. env):match("%zOC_INSTANCE=(%d)%z"))
	if n then return n end
	local args = (read_file("/proc/" .. pid .. "/cmdline") or ""):gsub("%z", " ")
	n = num(args:match("/etc/openclash_(%d)[/ ]") or args:match("/etc/openclash_(%d)$")
		or args:match("/tmp/openclash_(%d)") or args:match("/tmp/yaml_(%d)_")
		or args:match("/etc/init%.d/openclash_(%d)"))
	return n or 1
end

function M.exists(n)
	n = num(n)
	if not n then return false end
	if n == 1 then return true end
	return nfs.access("/etc/config/openclash_" .. n) and true or false
end

function M.list()
	local out = { 1 }
	for n = 2, M.MAX do
		if M.exists(n) then
			out[#out + 1] = n
		end
	end
	return out
end

function M.next_free()
	for n = 2, M.MAX do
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

-- Errors that stop instance n from running next to the other enabled instances.
-- opts.all: compare with every instance, enabled or not (used when saving in LuCI).
-- opts.src: the source CIDRs of instance n to check instead of those in UCI (a form's values).
function M.check(n, opts)
	opts = opts or {}
	n = num(n) or 1
	local c = opts.cursor or cursor()
	local errs = {}
	local function err(fmt, ...)
		errs[#errs + 1] = string.format(fmt, ...)
	end

	local my_src = opts.src or get_list(c, n, "instance_src_cidr")
	for _, cidr in ipairs(my_src) do
		if not M.cidr_valid(cidr) then
			err("instance %d: source CIDR %s is not a valid IPv4/IPv6 CIDR", n, cidr)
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

	for _, o in ipairs(M.list()) do
		if o ~= n and (opts.all or get(c, o, "enable") == "1") then
			local other_src = get_list(c, o, "instance_src_cidr")
			-- instance 1 may serve every source next to instances with source CIDRs: it then
			-- serves every source except theirs (exclusion set, ranges.sh)
			-- an instance 2..9 with an empty list is refused by its own check; it stands in the
			-- way of another instance only when its core runs (it started before the rule)
			local o_blocks = opts.all or M.core_running(o)
			if #my_src == 0 and #other_src == 0 and (n ~= 1 or o_blocks) then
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

-- Default ports and fake-ip range of a new instance n (docs/multi-instance.md).
function M.defaults(n)
	n = num(n) or 2
	local off = 100 * (n - 1)
	local d = {
		proxy_port = 7892 + off, tproxy_port = 7895 + off, mixed_port = 7893 + off,
		socks_port = 7891 + off, http_port = 7890 + off, dns_port = 7874 + off,
		cn_port = 9090 + off,
	}
	-- instance 1 keeps the upstream 198.18.0.1/16; instances 2..9 split 198.19.0.0/16 into
	-- eight /19 (8190 addresses each), one per instance
	if n >= 2 and n <= M.MAX then
		d.fakeip_range = string.format("198.19.%d.1/19", (n - 2) * 32)
	end
	return d
end

return M
