// Local, read-only measurements from the viewer's existing peer. The owner
// controls consent/visibility; this module has no authority to start a session.
const PERIOD_MS = 1000;
const MIN_WINDOW_MS = PERIOD_MS / 4, MAX_WINDOW_MS = 5 * PERIOD_MS;
const COUNTS = ["framesDecoded", "bytesReceived", "packetsReceived", "jitterBufferEmittedCount"];
const DURATIONS = ["jitterBufferDelay", "totalDecodeTime"];
const MONOTONIC = [...COUNTS, ...DURATIONS];
const isCount = n => Number.isSafeInteger(n) && n >= 0;
const isDuration = n => Number.isFinite(n) && n >= 0;
const dimension = n => isCount(n) && n > 0 ? n : null;

function emptyView() {
  return { width: null, height: null, fps: null, kbps: null, lossPct: null, rttMs: null,
    bufferMs: null, decodeMs: null, route: "unknown", transport: null };
}

function ratio(numerator, denominator, scale) {
  if (!isDuration(numerator) || !Number.isFinite(denominator) || denominator <= 0) return null;
  const value = (numerator / denominator) * scale;
  return Number.isFinite(value) ? value : null;
}

function only(report, accepts) {
  let found = null;
  for (const row of report.values()) {
    if (!accepts(row)) continue;
    if (found) return null; // An ambiguous relationship is not a measurement.
    found = row;
  }
  return found;
}

function linked(report, id, type, owner) {
  const row = typeof id === "string" && id.length ? report.get(id) : null;
  if (row?.type !== type || (owner !== undefined && row.transportId != null && row.transportId !== owner)) return null;
  return row;
}

function selectedPath(report, video, view) {
  const transport = video?.transportId != null ? linked(report, video.transportId, "transport") :
    only(report, row => row.type === "transport");
  // Nomination, success and byte counts alone do not identify the selected pair.
  const pair = linked(report, transport?.selectedCandidatePairId, "candidate-pair", transport?.id);
  if (!pair || (pair.state != null && pair.state !== "succeeded")) return;
  view.rttMs = ratio(pair.currentRoundTripTime, 1, 1000);
  const local = linked(report, pair.localCandidateId, "local-candidate", transport.id);
  const remote = linked(report, pair.remoteCandidateId, "remote-candidate", transport.id);
  if (local?.candidateType === "relay" || remote?.candidateType === "relay") {
    view.route = "relay";
    // A remote relay does not reveal its TURN leg; candidate.protocol is ICE, not TURN.
    const protocol = local?.candidateType === "relay" ? local.relayProtocol : null;
    if (["udp", "tcp", "tls"].includes(protocol)) view.transport = protocol;
  } else {
    const directTypes = ["host", "srflx", "prflx"];
    if (directTypes.includes(local?.candidateType) && directTypes.includes(remote?.candidateType)) {
      view.route = "direct";
      const protocol = local.protocol;
      if ((protocol === "udp" || protocol === "tcp") && (remote.protocol == null || protocol === remote.protocol)) {
        view.transport = protocol;
      }
    }
  }
}

// Keep only the identity and counters needed for the next interval; never retain a full report.
function baseline(row) {
  if (!row || !isCount(row.ssrc) || row.ssrc > 0xffffffff || !isDuration(row.timestamp)) return null;
  const sample = { id: typeof row.id === "string" ? row.id : null, ssrc: row.ssrc, timestamp: row.timestamp };
  for (const key of COUNTS) sample[key] = isCount(row[key]) ? row[key] : null;
  for (const key of DURATIONS) sample[key] = isDuration(row[key]) ? row[key] : null;
  // packetsLost is signed and can decrease on late or duplicate arrivals.
  sample.packetsLost = isCount(row.packetsLost) ? row.packetsLost : null;
  return sample;
}

function observe(report, previous, view) {
  // The invite accepts one video track. Don't combine distinct inbound sources
  // or describe whichever one happens to appear last during a transition.
  const video = only(report, row => row.type === "inbound-rtp" && row.kind === "video");
  selectedPath(report, video, view);
  view.width = dimension(video?.frameWidth);
  view.height = dimension(video?.frameHeight);
  const now = baseline(video);
  if (!now || !previous || now.id !== previous.id || now.ssrc !== previous.ssrc) return now;
  const ms = now.timestamp - previous.timestamp;
  if (ms <= 0) {
    // An identical cached sample can be skipped. Never anchor the next rate to an older
    // report, or to counters that moved while the measurement clock stood still.
    return ms === 0 && now.packetsLost === previous.packetsLost && MONOTONIC.every(k => now[k] === previous[k]) ? previous : null;
  }
  if (ms < MIN_WINDOW_MS || ms > MAX_WINDOW_MS || MONOTONIC.some(key =>
    now[key] !== null && previous[key] !== null && now[key] < previous[key])) return now;
  const delta = key => now[key] !== null && previous[key] !== null && now[key] >= previous[key] ?
    now[key] - previous[key] : null;
  const frames = delta("framesDecoded"), received = delta("packetsReceived"), lost = delta("packetsLost");
  view.fps = ratio(frames, ms, 1000);
  view.kbps = ratio(delta("bytesReceived"), ms, 8); // bits/ms = decimal kilobits/s
  if (received !== null && lost !== null) view.lossPct = ratio(lost, received + lost, 100);
  view.bufferMs = ratio(delta("jitterBufferDelay"), delta("jitterBufferEmittedCount"), 1000);
  view.decodeMs = ratio(delta("totalDecodeTime"), frames, 1000);
  return now;
}

export function createViewerStats({ win, getPeer, publish }) {
  let run = null, closed = false;
  function emit(view) {
    try { publish(view); } catch { /* A diagnostics renderer must not interrupt assistance. */ }
  }
  function stop() {
    if (run) {
      if (run.timer !== null) win.clearTimeout(run.timer);
      run.previous = run.peer = run.timer = null;
      run = null;
    }
    emit(emptyView());
  }
  async function poll(job) {
    if (run !== job) return;
    job.timer = null;
    let view = emptyView(), next = null;
    try {
      const peer = getPeer();
      if (peer !== job.peer) { job.peer = peer; job.previous = null; }
      if (typeof peer?.getStats === "function") {
        const report = await peer.getStats();
        if (job !== run) return; // A closed panel's pending read cannot refill a new panel.
        if (peer === getPeer()) next = observe(report, job.previous, view);
      }
    } catch { view = emptyView(); } // Do not surface raw browser errors or carry a stale baseline.
    if (run !== job) return;
    job.previous = next;
    emit(view);
    if (run === job) job.timer = win.setTimeout(() => poll(job), PERIOD_MS);
  }
  return {
    setActive(value) {
      if (closed) return;
      if (value === true) {
        if (run) return;
        run = { peer: null, previous: null, timer: null };
        void poll(run); // Schedule the next tick only after this one settles.
      } else if (run) stop();
    },
    close() { if (!closed) { closed = true; stop(); } },
  };
}
