-- Docker's json log path only contains the container id:
--   /var/lib/docker/containers/<id>/<id>-json.log
-- Look up the name/labels/image once per id from config.v2.json so VictoriaLogs
-- keeps the same `container`, `service` and `image` fields Alloy used to send.
local cache = {}

function add_name(tag, ts, record)
  local path = record["filename"]
  if path then
    local id = path:match("([0-9a-f]+)/[0-9a-f]+%-json%.log$")
    if id then
      local meta = cache[id]
      if not meta then
        local f = io.open("/var/lib/docker/containers/" .. id .. "/config.v2.json", "r")
        if f then
          local s = f:read("*a")
          f:close()
          local name = s:match('"Name"%s*:%s*"/([^"]+)"')
          local svc = s:match('"com%.docker%.compose%.service"%s*:%s*"([^"]+)"')
          local img = s:match('"Image"%s*:%s*"([^"]+)"')
          if name then
            meta = { name = name, svc = svc or "", img = img or "" }
            cache[id] = meta
          end
        end
      end
      if meta then
        record["container"] = meta.name
        if meta.svc ~= "" then record["service"] = meta.svc end
        if meta.img ~= "" then record["image"] = meta.img end
      end
    end
  end
  record["filename"] = nil

  -- JSON payloads already carry `_msg` (auth logEvent); plain lines use `log`.
  local log = record["log"]
  if log ~= nil then
    if record["_msg"] == nil then record["_msg"] = log:gsub("\r?\n$", "") end
    record["log"] = nil
  end
  return 1, ts, record
end
