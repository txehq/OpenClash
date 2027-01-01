-- The only way from the office network's LuCI pages to oc-officed. It decides nothing: it checks
-- who asks, takes one of the calls below, and passes the JSON of the daemon's answer on.
--
-- Before this runs, LuCI has checked the login and the request token (menu.json: "post"). LuCI
-- lets somebody with read access through too, so the write right is checked here.
--
-- No value from a request gets into a command, and none into a path but an id of fixed form.

local nixio = require "nixio"
local http = require "luci.http"
local context = require("luci.dispatcher").context

local GROUP = "openclash-office" -- acl.json
local SOCKET = "/var/run/oc-office/admin.sock"
local TIMEOUT = 45 -- seconds; the daemon answers at once, and looks at a router for up to 15

-- name = { method, path }; a GET needs the read right, all others the write right
local calls = {
	engineers         = { "GET", "/v1/engineers" },
	engineer          = { "GET", "/v1/engineers/{id}" },
	add               = { "POST", "/v1/engineers" },
	stop              = { "POST", "/v1/engineers/{id}/stop" },
	start             = { "POST", "/v1/engineers/{id}/start" },
	suspend           = { "POST", "/v1/engineers/{id}/suspend" },
	resume            = { "POST", "/v1/engineers/{id}/resume" },
	reload            = { "POST", "/v1/engineers/{id}/reload" },
	retry             = { "POST", "/v1/engineers/{id}/retry" },
	follow            = { "PUT", "/v1/engineers/{id}/follow" },
	subscription      = { "PUT", "/v1/engineers/{id}/subscription" },
	wifi_show         = { "POST", "/v1/engineers/{id}/wifi-password/show" },
	wifi_replace      = { "POST", "/v1/engineers/{id}/wifi-password/replace" },
	delete_preview    = { "GET", "/v1/engineers/{id}/delete-preview" },
	delete            = { "DELETE", "/v1/engineers/{id}" },
	control           = { "GET", "/v1/control" },
	control_profile   = { "PUT", "/v1/control/profile" },
	selections        = { "GET", "/v1/control/selections" },
	select            = { "PUT", "/v1/control/selections" },
	company_rules     = { "GET", "/v1/company-rules" },
	set_company_rules = { "PUT", "/v1/company-rules" },
	reload_all        = { "POST", "/v1/reload-all" },
	office_access     = { "GET", "/v1/office-access" },
	preflight         = { "GET", "/v1/preflight" },
	ops               = { "GET", "/v1/ops" },
	op                = { "GET", "/v1/ops/{id}" },
}

-- answer passes JSON on. Nothing of it may stay anywhere: it can hold a Wi-Fi password.
local function answer(status, text, json)
	http.status(status, text)
	http.header("Cache-Control", "no-store")
	http.prepare_content("application/json")
	http.write(json)
end

-- code and message are constants of this file
local function refuse(status, text, code, message)
	answer(status, text, '{"error":{"code":"%s","message":"%s"}}\n' % { code, message })
end

local function may(right)
	local group = ((context.authacl or {})["access-group"] or {})[GROUP]
	for _, r in ipairs(type(group) == "table" and group or {}) do
		if r == right then
			return true
		end
	end
	return false
end

-- output of a command that is a constant of this file
local function output(command)
	local p = io.popen(command .. " 2>/dev/null </dev/null", "r")
	local out = p and p:read("*a") or ""
	if p then
		p:close()
	end
	return out
end

local function enabled()
	return output("/sbin/uci -q get oc-office.office.enabled"):match("^1%s*$") ~= nil
end

-- who acts, for the daemon's 90-day log. Nothing in the name can end the header.
local function actor()
	local user = context.authuser
	return type(user) == "string" and #user <= 256 and user:match("^%C+$") and user or "unknown"
end

-- exchange returns nil when nobody listens, and false when the answer did not come.
-- HTTP/1.0, so that the answer is not in chunks and ends with the connection.
local function exchange(method, path, body)
	local s = nixio.socket("unix", "stream")
	if not s then
		return nil
	end
	s:setopt("socket", "rcvtimeo", TIMEOUT)
	s:setopt("socket", "sndtimeo", TIMEOUT)
	if not s:connect(SOCKET) then
		s:close()
		return nil
	end
	local out = table.concat({ method, " ", path, " HTTP/1.0\r\nHost: oc-office\r\nX-Office-Actor: ", actor(),
		"\r\nContent-Type: application/json\r\nContent-Length: ", #body, "\r\n\r\n", body })
	while #out > 0 do
		local n = s:send(out)
		if not n or n < 1 then
			break -- it may have answered already; if not, there is no answer to read
		end
		out = out:sub(n + 1)
	end
	local parts = {}
	while true do
		local part = s:recv(8192)
		if not part then -- an error or the timeout: what is there may be cut
			parts = {}
			break
		elseif part == "" then
			break
		end
		parts[#parts + 1] = part
	end
	s:close()
	local head, json = table.concat(parts):match("^(.-)\r\n\r\n(.*)$")
	local status, text = (head or ""):match("^HTTP/1%.%d (%d%d%d) ([%w '-]+)")
	if not status then
		return false
	end
	return { status = tonumber(status), text = text, json = json }
end

-- turn_on is the only thing that happens without the daemon, which does not run before it
local function turn_on()
	nixio.syslog("notice", "openclash-office: turned on by " .. actor())
	-- a start changes nothing when it runs already, for instance turned on by somebody else just now
	local ok = output("{ /sbin/uci set oc-office.office.enabled=1 && /sbin/uci commit oc-office &&" ..
		" /etc/init.d/oc-office enable >/dev/null && /etc/init.d/oc-office start >/dev/null && echo ok; }")
	if ok:match("ok%s*$") and enabled() then
		answer(200, "OK", '{"on":true}\n')
	else
		refuse(500, "Internal Server Error", "internal", "It could not be turned on. See the system log.")
	end
end

local M = {}

function M.api()
	local name, id, body = http.formvalue("call"), http.formvalue("id"), http.formvalue("body")
	local call = type(name) == "string" and calls[name]
	if not call and name ~= "turn_on" then
		return refuse(400, "Bad Request", "bad_request", "There is no such call.")
	end
	if not may(call and call[1] == "GET" and "read" or "write") then
		return refuse(403, "Forbidden", "forbidden", "Your account may not do this.")
	end
	if name == "turn_on" then
		return turn_on()
	end
	local method, path = call[1], call[2]
	if path:find("{id}", 1, true) then
		if type(id) ~= "string" or #id > 64 or not id:match("^%l+_[%l%d]+$") then
			return refuse(400, "Bad Request", "bad_request", "The id is not valid.")
		end
		path = path:gsub("{id}", id)
	end
	if not enabled() then
		-- the same check without the daemon: it changes nothing
		local json = name == "preflight" and output("/usr/sbin/oc-office preflight --offline") or ""
		if json:match('^%s*{.*"problems"') then
			return answer(200, "OK", json)
		end
		return refuse(503, "Service Unavailable", "off", "The office network is turned off.")
	end
	local r = exchange(method, path, type(body) == "string" and method ~= "GET" and body or "")
	if r then
		return answer(r.status, r.text, r.json)
	elseif r == false then
		return refuse(504, "Gateway Timeout", "no_answer", "The office network's service did not answer.")
	end
	return refuse(503, "Service Unavailable", "not_running", "The office network is on, but its service is not running. See the system log.")
end

return M
