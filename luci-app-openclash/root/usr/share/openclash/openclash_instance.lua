#!/usr/bin/lua
-- OpenClash multi-instance helper (TXE-12019, docs/multi-instance.md).
--   openclash_instance.lua check <n>...   errors that keep these instances from running, exit 1 if any
--   openclash_instance.lua check-all <n>  the same against every configured instance
--   openclash_instance.lua defaults <n>   default ports/fake-ip of a new instance n, as key=value
--   openclash_instance.lua plan <n>       the same when instance n can be added now, else the
--                                         reasons why not, exit 1 (TXE-13739)
--   openclash_instance.lua settings       the limit and the blocks of the instances from 10 up, as
--                                         key=value; the errors in them on stderr, exit 1 if any
--   openclash_instance.lua list           the instances that exist
--   openclash_instance.lua next           the smallest free instance number up to the limit

local I = require "luci.openclash_instance"
local cmd, n = arg[1], tonumber(arg[2])

local function print_values(d)
	local keys = {}
	for k in pairs(d) do keys[#keys + 1] = k end
	table.sort(keys)
	for _, k in ipairs(keys) do print(k .. "=" .. tostring(d[k])) end
end

if cmd == "check" or cmd == "check-all" then
	local list = {}
	for i = 2, math.max(#arg, 2) do list[#list + 1] = tonumber(arg[i]) or 1 end
	local errs = I.check_many(list, cmd == "check-all")
	for _, e in ipairs(errs) do print(e) end
	os.exit(#errs > 0 and 1 or 0)
elseif cmd == "defaults" then
	print_values(I.defaults(n or 2))
elseif cmd == "plan" then
	local d, errs = I.plan(n)
	if #errs > 0 then
		for _, e in ipairs(errs) do print(e) end
		os.exit(1)
	end
	print_values(d)
elseif cmd == "settings" then
	local s, errs = I.settings()
	if #errs == 0 then errs[1] = I.pool_error(s) end
	s.fakeip_pool = table.concat(s.fakeip_pool, " ")
	s.mark_base = string.format("0x%x", s.mark_base)
	print_values(s)
	for _, e in ipairs(errs) do io.stderr:write(e .. "\n") end
	os.exit(#errs > 0 and 1 or 0)
elseif cmd == "list" then
	for _, i in ipairs(I.list()) do print(i) end
elseif cmd == "next" then
	local f = I.next_free()
	if not f then os.exit(1) end
	print(f)
else
	io.stderr:write("usage: openclash_instance.lua check|check-all|defaults|plan|settings|list|next [n]\n")
	os.exit(2)
end
