-- Replaces the value of a key if it holds the old one.
-- KEYS[1] key, ARGV[1] old value, ARGV[2] new value, ARGV[3] ttl in milliseconds.
-- Returns 1, or 0 when the key holds something else.
local v = redis.call('GET', KEYS[1])
if v ~= ARGV[1] and v ~= ARGV[2] then
  return 0
end
redis.call('SET', KEYS[1], ARGV[2], 'PX', ARGV[3])
return 1
