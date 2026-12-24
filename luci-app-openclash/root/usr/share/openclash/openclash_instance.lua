#!/usr/bin/lua
-- OpenClash multi-instance helper (TXE-12019, docs/multi-instance.md).
--   openclash_instance.lua check <n>      errors that keep instance n from running, exit 1 if any
--   openclash_instance.lua check-all <n>  the same against every configured instance
--   openclash_instance.lua defaults <n>   default ports/fake-ip of a new instance n, as key=value
--   openclash_instance.lua list           the instances that exist
--   openclash_instance.lua next           the smallest free instance number

local I = require "luci.openclash_instance"
local cmd, n = arg[1], tonumber(arg[2])

if cmd == "check" or cmd == "check-all" then
	local errs = I.check(n or 1, { all = (cmd == "check-all") })
	for _, e in ipairs(errs) do print(e) end
	os.exit(#errs > 0 and 1 or 0)
elseif cmd == "defaults" then
	local d = I.defaults(n or 2)
	local keys = {}
	for k in pairs(d) do keys[#keys + 1] = k end
	table.sort(keys)
	for _, k in ipairs(keys) do print(k .. "=" .. tostring(d[k])) end
elseif cmd == "list" then
	for _, i in ipairs(I.list()) do print(i) end
elseif cmd == "next" then
	local f = I.next_free()
	if not f then os.exit(1) end
	print(f)
else
	io.stderr:write("usage: openclash_instance.lua check|check-all|defaults|list|next [n]\n")
	os.exit(2)
end
