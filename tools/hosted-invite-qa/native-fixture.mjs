// Test-only receiver for the real v2 client in internal/webnative. No capture,
// OS input sink, remote target argument, HTTP/RPC approval endpoint or audio source.
import net from 'node:net';
import dgram from 'node:dgram';
import { once } from 'node:events';
import { randomBytes, timingSafeEqual } from 'node:crypto';
import { WIDTH, HEIGHT, FPS, codecConfig, idrForFrame } from './pattern.mjs';

const LOCAL = '127.0.0.1';
// Mirrors the small allowlisted subset of internal/proto/{proto,media_binding}.go.
const C = { hello: 1, serverInfo: 2, input: 4, ping: 5, pong: 6, codec: 7,
  displayList: 8, select: 9, auth: 20, credential: 21, keyframe: 28, clientInfo: 31, binding: 37 };
const A = { ok: 0, bad: 1, required: 2, wait: 4, rejected: 5 };
const MTU = 1400, VIDEO_MAGIC = 0x564f;
const MAX_CLIENT_INFO = 8192, MAX_BUFFERED = 64 * 1024, MAX_EVENTS = 10_000;

function words(...values) {
  const b = Buffer.alloc(4 * values.length);
  values.forEach((v, i) => b.writeUInt32LE(v, i * 4));
  return b;
}
function displayList() {
  const desc = Buffer.alloc(60);
  desc.writeUInt32LE(WIDTH, 12); desc.writeUInt32LE(HEIGHT, 16); desc.writeUInt32LE(1, 24);
  desc.write('Synthetic quadrants', 28, 32, 'ascii');
  return Buffer.concat([words(C.displayList, 1), desc]);
}
function allowedInput([kind, a, b, c, d]) {
  const bit = v => v === 0 || v === 1;
  switch (kind) {
  case 1: return a >= 0 && a <= 65535 && b >= 0 && b <= 65535 && c === 0 && d === 0;
  case 3: return a >= 1 && a <= 3 && bit(b) && c === 0 && d === 0;
  case 4: return a !== 0 && a >= -360 && a <= 360 && a % 120 === 0 && !b && !c && !d;
  case 5: return a >= 0 && a <= 255 && b >= 0 && b <= 255 && !!(a || b) && bit(c) && bit(d);
  default: return false;
  }
}

async function bindUDP() {
  const socket = dgram.createSocket('udp4');
  const listening = once(socket, 'listening');
  socket.bind({ address: LOCAL, port: 0, exclusive: true });
  try { await listening; return socket; }
  catch (err) { try { socket.close(); } catch {} throw err; }
}

class NativeSession {
  #fixture; #tcp; #tcpClosed; #ended = false; #timer; #opening; #binding;
  #udp = {}; #closing = [];
  stage = 'hello'; trace = []; rx = Buffer.alloc(0); events = [];
  frames = 0; packets = 0; peers = { V: 0, A: 0 }; bound = false; closed = false;
  declaredBinding = false; requested1080p60 = false;

  constructor(fixture, tcp) {
    this.#fixture = fixture; this.#tcp = tcp; tcp.setNoDelay(true);
    this.#tcpClosed = new Promise(resolve => tcp.once('close', () => {
      this.#end(); this.stage = 'closed'; this.closed = true; resolve();
    }));
    tcp.on('error', () => { if (!this.#ended) this.#fail(); });
    tcp.on('data', chunk => {
      if (this.#ended) return;
      if (this.rx.length + chunk.length > MAX_BUFFERED) return this.#fail();
      this.rx = this.rx.length ? Buffer.concat([this.rx, chunk]) : chunk;
      try { while (this.rx.length && !this.#ended && this.#consume()) {} }
      catch { this.#fail(); }
    });
  }

  #take(n) {
    if (this.rx.length < n) return null;
    const part = this.rx.subarray(0, n); this.rx = this.rx.subarray(n); return part;
  }
  #blob(max) {
    if (this.rx.length < 8) return null;
    const n = this.rx.readUInt32LE(4);
    if (!n || n > max) throw new Error('invalid blob length');
    return this.#take(8 + n)?.subarray(8);
  }
  #consume() {
    if (this.stage === 'waiting' || this.stage === 'opening') throw new Error('unexpected control traffic');
    if (this.rx.length < 4) return false;
    const type = this.rx.readUInt32LE();
    switch (this.stage) {
    case 'hello': {
      if (type !== C.hello) throw new Error('expected hello');
      const hello = this.#take(8); if (!hello) return false;
      if (hello.readUInt32LE(4) !== 2) throw new Error('invalid version');
      this.#tcp.write(words(C.auth, A.required)); this.trace.push('required'); this.stage = 'credential'; break;
    }
    case 'credential': {
      if (type !== C.credential) throw new Error('expected credential');
      const pw = this.#blob(63); if (!pw) return false;
      const expected = this.#fixture.credential;
      if (pw.length !== expected.length || !timingSafeEqual(pw, expected)) {
        this.#fixture.failure = true; this.#end(); this.#tcp.end(words(C.auth, A.bad)); break;
      }
      this.#tcp.write(words(C.auth, A.wait)); this.trace.push('wait'); this.stage = 'waiting'; break;
    }
    case 'clientInfo': {
      if (type !== C.clientInfo) throw new Error('expected client capabilities');
      const body = this.#blob(MAX_CLIENT_INFO); if (!body) return false;
      const caps = JSON.parse(body.toString('utf8'));
      if (caps?.mediaBindingV1 !== true) throw new Error('bound media required');
      this.declaredBinding = true; this.requested1080p60 = caps.invite1080p60 === true;
      this.#tcp.write(displayList()); this.stage = 'select'; break;
    }
    case 'select': {
      if (type !== C.select) throw new Error('expected display selection');
      const selected = this.#take(8); if (!selected) return false;
      if (selected.readUInt32LE(4) !== 0) throw new Error('unknown display');
      this.stage = 'opening'; this.#opening = this.#offerMedia().catch(() => this.#fail()); break;
    }
    case 'media':
      if (type === C.keyframe || type === C.ping) {
        this.#take(4); if (type === C.ping) this.#tcp.write(words(C.pong));
        // Every fixture picture is an IDR; the next scheduled tick serves PLI.
      } else if (type === C.input && this.bound && this.frames > 0) {
        const data = this.#take(24); if (!data) return false;
        const tuple = [data.readUInt32LE(4), ...[8, 12, 16, 20].map(i => data.readInt32LE(i))];
        if (!allowedInput(tuple) || this.events.length >= MAX_EVENTS) throw new Error('invalid virtual input');
        this.events.push(tuple); // The observer is an array, never an OS input function.
      } else throw new Error('unexpected control message');
      break;
    default: throw new Error('unexpected state');
    }
    return true;
  }

  // The QA owner calls this locally, after a real receiver-console click.
  answer(allow) {
    if (this.stage !== 'waiting' || this.#ended || typeof allow !== 'boolean') throw new Error('no pending decision');
    this.trace.push(allow ? 'ok' : 'rejected');
    if (allow) { this.stage = 'clientInfo'; this.#tcp.write(words(C.auth, A.ok)); }
    else { this.#end(); this.#tcp.end(words(C.auth, A.rejected)); }
  }
  async #offerMedia() {
    // No UDP sockets, binding, configuration or frames before explicit acceptance.
    for (const marker of ['V', 'A']) {
      const socket = await bindUDP();
      if (this.#ended) { this.#closeUDP(socket); return; }
      this.#udp[marker] = socket;
      socket.on('error', () => this.#fail());
      socket.on('message', (data, peer) => this.#register(marker, data, peer));
    }
    this.#binding = randomBytes(32);
    const kbps = Math.ceil(idrForFrame(0).length * FPS * 8 / 1000);
    this.stage = 'media';
    this.#tcp.write(Buffer.concat([words(C.serverInfo, this.#udp.V.address().port, this.#udp.A.address().port,
      WIDTH, HEIGHT, FPS, kbps, C.binding), this.#binding, words(C.codec, codecConfig.length), codecConfig]));
  }
  #register(marker, data, peer) {
    if (this.#ended || this.stage !== 'media' || peer.address !== LOCAL ||
        data.length !== 33 || data[0] !== marker.charCodeAt(0) || !timingSafeEqual(data.subarray(1), this.#binding)) return;
    const port = this.peers[marker]; if (port && port !== peer.port) return; // pin first valid endpoint
    this.peers[marker] = peer.port;
    if (this.bound || !this.peers.V || !this.peers.A) return;
    this.bound = true; this.sendFrame();
    this.#timer = setInterval(() => this.sendFrame(), Math.round(1000 / FPS));
  }
  // Prototype method: the browser test temporarily gates ticks after the first
  // profile IDR, then removes its override. A connected peer is not a painted frame.
  sendFrame() {
    if (this.#ended || !this.bound) return;
    const data = idrForFrame(this.frames), id = this.frames & 0xffff, count = Math.ceil(data.length / MTU);
    for (let i = 0; i < count; i++) {
      const frag = data.subarray(i * MTU, (i + 1) * MTU), header = Buffer.alloc(10);
      [VIDEO_MAGIC, id, i, count, frag.length].forEach((v, j) => header.writeUInt16LE(v, 2 * j));
      this.#udp.V.send([header, frag], this.peers.V, LOCAL, err => { if (err) this.#fail(); });
      this.packets++;
    }
    this.frames++;
  }
  #fail() { if (!this.#ended) { this.#fixture.failure = true; this.revoke(); } }
  #closeUDP(s) { this.#closing.push(new Promise(resolve => s.close(resolve))); }
  #end() {
    if (this.#ended) return;
    this.#ended = true; this.stage = 'ending'; this.rx = Buffer.alloc(0); clearInterval(this.#timer);
    for (const s of Object.values(this.#udp)) this.#closeUDP(s);
    this.#binding?.fill(0);
  }
  revoke() { this.#end(); this.#tcp.destroy(); }
  async drained() { await this.#tcpClosed; await this.#opening; await Promise.all(this.#closing); }
}

export async function startFixture() {
  const fixture = { sessions: [], failure: false,
    credential: Buffer.from(randomBytes(18).toString('base64url'), 'ascii') };
  const server = net.createServer(socket => {
    if (socket.remoteAddress !== LOCAL) { socket.destroy(); return; }
    fixture.sessions.push(new NativeSession(fixture, socket));
  });
  const listening = once(server, 'listening');
  server.listen({ host: LOCAL, port: 0, exclusive: true }); await listening;
  fixture.address = `${LOCAL}:${server.address().port}`;
  server.on('error', () => { fixture.failure = true; });
  let closing;
  fixture.close = () => closing ??= (async () => {
    const stopped = new Promise(resolve => server.close(resolve));
    for (const session of fixture.sessions) session.revoke();
    await stopped; await Promise.all(fixture.sessions.map(s => s.drained()));
    fixture.credential.fill(0);
  })();
  return fixture;
}
