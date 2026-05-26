-- benchmarks/wrk/basic.lua
-- Basic wrk throughput test for EdgeFlow.
--
-- Usage:
--   wrk -t4 -c100 -d30s -s benchmarks/wrk/basic.lua http://localhost:8080
--
-- The script cycles through a set of paths on each request and prints a
-- summary table when the run completes.

wrk.method  = "GET"
wrk.headers["Accept"]     = "text/html"
wrk.headers["User-Agent"] = "wrk-edgeflow-bench/1.0"

-- Paths to cycle through.
local paths = {
  "/",
  "/api/v1/products",
  "/api/v1/users",
  "/api/v1/categories",
  "/about",
  "/static/style.css",
  "/health",
}

local counter = 0

-- request is called for every HTTP request wrk sends.
function request()
  counter = counter + 1
  local path = paths[(counter % #paths) + 1]
  return wrk.format(nil, path)
end

-- done is called after the benchmark finishes. It receives a summary table
-- and per-thread latency data.
function done(summary, latency, requests)
  io.write("\n")
  io.write("=======================================================\n")
  io.write("  EdgeFlow wrk Benchmark Results\n")
  io.write("=======================================================\n")
  io.write(string.format("  Requests/sec:  %.2f\n", summary.requests / (summary.duration / 1e6)))
  io.write(string.format("  Transfer/sec:  %.2f KB\n", (summary.bytes / (summary.duration / 1e6)) / 1024))
  io.write(string.format("  Total reqs:    %d\n", summary.requests))
  io.write(string.format("  Total errors:  %d\n", summary.errors.status + summary.errors.connect + summary.errors.read + summary.errors.write + summary.errors.timeout))
  io.write("-------------------------------------------------------\n")
  io.write("  Latency Distribution\n")
  io.write(string.format("    50%%:  %.2f ms\n", latency:percentile(50) / 1000))
  io.write(string.format("    75%%:  %.2f ms\n", latency:percentile(75) / 1000))
  io.write(string.format("    90%%:  %.2f ms\n", latency:percentile(90) / 1000))
  io.write(string.format("    95%%:  %.2f ms\n", latency:percentile(95) / 1000))
  io.write(string.format("    99%%:  %.2f ms\n", latency:percentile(99) / 1000))
  io.write("=======================================================\n")
end
