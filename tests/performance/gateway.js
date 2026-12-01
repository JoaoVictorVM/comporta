// Load scenario for the latency targets. The same script runs twice per mode:
// once straight at the fake provider and once through the gateway, on the same
// runner and with the same payload, so the difference of the percentiles is
// the time the gateway adds.
//
// Environment: TARGET (base URL), API_KEY (empty for the direct run), MODE
// (json or stream), RATE (iterations per second), WARMUP and DURATION (k6
// durations), PAYLOAD (request body file), SUMMARY (output JSON path).
import http from "k6/http";
import { check } from "k6";

const rate = Number(__ENV.RATE || 200);
const warmup = __ENV.WARMUP || "30s";
const duration = __ENV.DURATION || "5m";
const stream = __ENV.MODE === "stream";
const body = open(__ENV.PAYLOAD);
const url = `${__ENV.TARGET}/v1/chat/completions`;
const headers = { "Content-Type": "application/json" };
if (__ENV.API_KEY) {
  headers.Authorization = `Bearer ${__ENV.API_KEY}`;
}

function constant(startTime, length) {
  return {
    executor: "constant-arrival-rate",
    rate: rate,
    timeUnit: "1s",
    duration: length,
    startTime: startTime,
    preAllocatedVUs: 100,
    maxVUs: 1000,
  };
}

// The thresholds always pass; they exist so that the summary carries the
// sub-metrics of the measured scenario only, without the warm-up.
export const options = {
  discardResponseBodies: !stream,
  summaryTrendStats: ["avg", "p(50)", "p(95)", "p(99)", "max"],
  scenarios: {
    warmup: constant("0s", warmup),
    measure: constant(warmup, duration),
  },
  thresholds: {
    "http_req_duration{scenario:measure}": ["p(95)>=0"],
    "http_req_waiting{scenario:measure}": ["p(95)>=0"],
    "http_reqs{scenario:measure}": ["count>=0"],
    "http_req_failed{scenario:measure}": ["rate>=0"],
    "dropped_iterations{scenario:measure}": ["count>=0"],
  },
};

export default function () {
  const res = http.post(url, body, { headers: headers });
  check(res, { "status is 200": (r) => r.status === 200 });
}

function value(data, name, stat) {
  const metric = data.metrics[name];
  if (!metric || metric.values[stat] === undefined) {
    return null;
  }
  return metric.values[stat];
}

export function handleSummary(data) {
  const summary = {
    requests: value(data, "http_reqs{scenario:measure}", "count") || 0,
    failed: value(data, "http_req_failed{scenario:measure}", "passes") || 0,
    dropped_iterations: value(data, "dropped_iterations{scenario:measure}", "count") || 0,
    p50_duration_ms: value(data, "http_req_duration{scenario:measure}", "p(50)"),
    p95_duration_ms: value(data, "http_req_duration{scenario:measure}", "p(95)"),
    p95_waiting_ms: value(data, "http_req_waiting{scenario:measure}", "p(95)"),
  };
  return { [__ENV.SUMMARY]: JSON.stringify(summary) };
}
