-- Takes a key unless another owner holds it.
-- KEYS[1] key, ARGV[1] value, ARGV[2] ttl in milliseconds.
-- Returns the value of the other owner, or nil when the key now holds ARGV[1].
local v = redis.call('GET', KEYS[1])
if v and v ~= ARGV[1] then
  return v
end
redis.call('SET', KEYS[1], ARGV[1], 'PX', ARGV[2])
return false
