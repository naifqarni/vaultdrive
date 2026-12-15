// The web client's vrfVerify (packages/key-transparency/lib/verification/vrf.ts at the
// pinned commit), with CryptoProxy.computeHash replaced by node:crypto.
import { CURVE, Point } from '@noble/ed25519';
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
const N = 16, ptLen = 32, CO_FACTOR = 8n;
const sha512 = (...parts) => new Uint8Array(createHash('sha512').update(Buffer.concat(parts.map((p) => Buffer.from(p)))).digest());
const hex = (u) => Buffer.from(u).toString('hex');
const stringToScalar = (a) => BigInt(`0x${hex(Uint8Array.from(a).reverse())}`);
const stringToPoint = (a) => { if (a.length !== ptLen) throw new Error('len'); return Point.fromHex(a); };
const decodeProof = (pi) => {
  if (pi.length !== 2 * ptLen + N) throw new Error('Inconsistent proof length');
  const Gamma = stringToPoint(pi.slice(0, ptLen));
  const c = stringToScalar(pi.slice(ptLen, ptLen + N));
  const s = stringToScalar(pi.slice(ptLen + N, 2 * ptLen + N));
  if (s >= CURVE.P) throw new Error('Scalar from proof out of range');
  return { Gamma, c, s };
};
const hashToCurveTAI = (alpha, Y) => {
  for (let ctr = 0; ctr <= 0xff; ctr++) {
    const hash = sha512(new Uint8Array([3, 1]), Y, alpha, new Uint8Array([ctr, 0]));
    let H; try { H = stringToPoint(hash.slice(0, ptLen)); } catch { continue; }
    if (!H.equals(Point.BASE)) return H.multiply(CO_FACTOR);
  }
  throw new Error('fail');
};
const hashPoints = (...points) => stringToScalar(sha512(new Uint8Array([3, 2]), ...points.map((p) => p.toRawBytes()), new Uint8Array([0])).slice(0, N));
const proofToHash = (Gamma) => sha512(new Uint8Array([3, 3]), Gamma.multiply(CO_FACTOR).toRawBytes(), new Uint8Array([0]));
const vrfVerify = (alpha, pi, key) => {
  const Y = stringToPoint(key); const H = hashToCurveTAI(alpha, key); const { Gamma, c, s } = decodeProof(pi);
  const U = Point.BASE.multiply(s).subtract(Y.multiply(c));
  const V = H.multiply(s).subtract(Gamma.multiply(c));
  if (hashPoints(H, Gamma, U, V) !== c) throw new Error('Verification failed');
  return proofToHash(Gamma);
};
const fx = JSON.parse(readFileSync(process.argv[2], 'utf8'));
let n = 0;
for (const v of fx.Vectors) {
  const out = vrfVerify(Buffer.from(v.Alpha, 'utf8'), Buffer.from(v.Proof, 'hex'), Buffer.from(fx.Public, 'hex'));
  if (hex(out) !== v.Output) throw new Error(`output mismatch for ${v.Alpha}`);
  const bad = Buffer.from(v.Proof, 'hex'); bad[40] ^= 1;
  let failed = false; try { vrfVerify(Buffer.from(v.Alpha, 'utf8'), bad, Buffer.from(fx.Public, 'hex')); } catch { failed = true; }
  if (!failed) throw new Error('tampered proof verified');
  n++;
}
console.log(`ok: ${n} proofs verified by the client's code`);
