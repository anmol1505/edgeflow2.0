-- benchmarks/wrk/cache-test.lua
-- wrk cache-performance test for EdgeFlow.
--
-- Always requests the same path to maximise cache HITs. Tracks X-Cache
-- header statistics across all responses.
--
-- Usage:
--   wrk -t4 -c100 -d30s -s benchmarks/wrk/cache-test.lua http://localhost:8080

wrk.method  = "GET"
wrk.headers["Accept"]     = "text/html"
wrk.headers["User-Agent"] = "wrk-edgeflow-cache/1.0"

-- Single path to keep the response cached.
local CACHE_PATH = "/"

-- Per-thread counters (thread-local, no locking needed).
local hits   = 0
local misses = 0
local bypass = 0
local other  = 0
local total  = 0

function request()
  return wrk.format(nil, CACHE_PATH)
end

-- response is called for every completed HTTP response. We inspect the
-- X-Cache header to classify each response.
function response(status, headers, body)
  total = total + 1
  local xcache = headers["X-Cache"]
  if xcache == "HIT" then
    hits = hits + 1
  elseif xcache == "MISS" then
    misses = misses + 1
  elseif xcache == "BYPASS" then
    bypass = bypass + 1
  else
    other = other + 1
  end
end

function done(summary, latency, requests)
  io.write("\n")
  io.write("=======================================================\n")
  io.write("  EdgeFlow Cache Benchmark Results\n")
  io.write("=======================================================\n")
  io.write(string.format("  Requests/sec:  %.2f\n", summary.requests / (summary.duration / 1e6)))
  io.write(string.format("  Total reqs:    %d\n", summary.requests))
  io.write("-------------------------------------------------------\n")
  io.write("  X-Cache Header Distribution (this thread)\n")
  io.write(string.format("    HIT:    %d\n", hits))
  io.write(string.format("    MISS:   %d\n", misses))
  io.write(string.format("    BYPASS: %d\n", bypass))
  io.write(string.format("    OTHER:  %d\n", other))
  io.write(string.format("    TOTAL:  %d\n", total))
  if total > 0 then
    io.write(string.format("    Hit %%:  %.2f%%\n", (hits / total) * 100))
  end
  io.write("-------------------------------------------------------\n")
  io.write("  Latency Distribution\n")
  io.write(string.format("    50%%:  %.2f ms\n", latency:percentile(50) / 1000))
  io.write(string.format("    90%%:  %.2f ms\n", latency:percentile(90) / 1000))
  io.write(string.format("    99%%:  %.2f ms\n", latency:percentile(99) / 1000))
  io.write("=======================================================\n")
end
