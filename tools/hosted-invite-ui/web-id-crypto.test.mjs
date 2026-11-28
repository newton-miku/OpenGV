import test from "node:test";
import assert from "node:assert/strict";
import { webcrypto } from "node:crypto";
import { createWebIDKey, openWebIDFragment } from "../../web/hosted-invite/web-id-crypto.mjs";

// Public interop test vector ONLY. P-256 scalars 1 and 2; no live tickets.
const subtle = webcrypto.subtle;
const id = "123456789", rid = "AAECAwQFBgcICQoLDA0ODw";
const env = {hostKey:"BHzyexiNA09-ilI4AwS1GsPAiWnid_IbNaYLSPxHZpl4B3dVENuO0EApPZrGn3Qw27p9reY86YIpngS3nSJ4c9E", iv:"ZGVmZ2hpamtsbW5v", box:"6CkTGMhk03toXLqjQjRMpz8xp-I63qyZx7Q7oKvVAA9m-8TrSf4EANLdiEh8XinYBPj764ALP28NeJ09dQX-j91g9vpDbmhZsm95lj6WLzaM9CtaFp3qa9wBplLa7Cc9s8mEfjpLqYomj12iPRPK01dhrDEq7sRpZVHNfxKNGMZkEst-CQ"};
const fragment = "#r=AwMDAwMDAwMDAwMDAwMDAw&t=BAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQ&k=BQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQUFBQU";
const jwk = {kty:"EC", crv:"P-256", x:"axfR8uEsQkf4vOblY6RA8ncDfYEt6zOg9KE5RdiYwpY", y:"T-NC4v4af5uO5-tKfA-eFivOM1drMV7Oy7ZAaDe_UfU", d:"AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAE", ext:true};
const knownKey = () => subtle.importKey("jwk", jwk, {name:"ECDH",namedCurve:"P-256"}, false, ["deriveBits"]);
const change = s => (s[0] === "A" ? "B" : "A") + s.slice(1);

test("ID handoff opens an independent authenticated P-256/HKDF/AES-GCM fixture", async () => {
  const key = await knownKey();
  assert.equal(await openWebIDFragment(subtle,key,id,rid,env),fragment);
  assert.equal(await openWebIDFragment(subtle,key,id,rid,{state:"ready",...env}),fragment);
});

test("browser keys are unique and private scalar is not exportable", async () => {
  const a = await createWebIDKey(subtle), b = await createWebIDKey(subtle);
  assert.notEqual(a.viewerKey,b.viewerKey);
  assert.equal(Buffer.from(a.viewerKey,"base64url").length,65);
  assert.equal(Buffer.from(a.viewerKey,"base64url")[0],4);
  assert.equal(a.privateKey.extractable,false);
  await assert.rejects(subtle.exportKey("jwk",a.privateKey));
  await assert.rejects(openWebIDFragment(subtle,a.privateKey,id,rid,env),/invalid device-ID handoff/);
});

test("wrong device, request, role, point, nonce, tag and extraneous metadata stay closed", async () => {
  const key = await knownKey();
  const matrix = [["123456788",rid,env],["023456789",rid,env],[id,change(rid),env],[id,rid,{...env,state:"waiting"}],
    [id,rid,{...env,address:"local"}],[id,rid,{...env,hostKey:change(env.hostKey)}],[id,rid,{...env,iv:change(env.iv)}],
    [id,rid,{...env,box:change(env.box)}],[id,rid,{...env,box:env.box+"="}],[id,rid,{...env,iv:""}],[id,rid,null]];
  for (const [d,r,e] of matrix) await assert.rejects(openWebIDFragment(subtle,key,d,r,e),/^Error: OpenGV: invalid device-ID handoff$/);
});
