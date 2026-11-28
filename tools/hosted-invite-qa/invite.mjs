// Independent QA decoder. Use material in memory only; never log or return it in evidence.
import { createHmac } from 'node:crypto';

function token(s, size) {
  if (s.length !== Math.ceil(size * 8 / 6)) return null;
  const b = Buffer.from(s, 'base64url');
  if (b.length === size && b.toString('base64url') === s) return b;
  b.fill(0); return null;
}

export function inviteParts(hash) {
  if (typeof hash !== 'string') return null;
  if (hash.length === 46 && hash.startsWith('#2.')) {
    const payload = hash.slice(3), bytes = token(payload, 32);
    if (!bytes) return null;
    const secret = bytes.subarray(0, 16), seed = secret.toString('base64url'), room = bytes.subarray(16).toString('base64url');
    const field = label => {
      const v = createHmac('sha256', secret).update('OpenGV/hosted-invite/v2/' + label + '\n' + room).digest();
      try { return v.toString('base64url'); } finally { v.fill(0); }
    };
    try { return { room, ticket: field('ticket'), proofKey: field('key'), seed, payload }; }
    finally { bytes.fill(0); }
  }
  if (hash.length !== 117) return null;
  const m = /^#r=([A-Za-z0-9_-]{22})&t=([A-Za-z0-9_-]{43})&k=([A-Za-z0-9_-]{43})$/.exec(hash);
  if (!m) return null;
  for (const [s, n] of [[m[1], 16], [m[2], 32], [m[3], 32]]) {
    const bytes = token(s, n); if (!bytes) return null; bytes.fill(0);
  }
  return { room: m[1], ticket: m[2], proofKey: m[3], seed: null };
}
