// The web client's getMerkleTreePath, verifyNeighbors and computeLeafValue
// (packages/key-transparency/lib/verification/verifyProofs.ts at the pinned commit), with
// CryptoProxy.computeHash replaced by node:crypto. Usage: node tree_client.mjs tree.json
import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';
const KT_LEN = 32, LEFT_N = 1;
const sha256 = (d) => new Uint8Array(createHash('sha256').update(d).digest());
const merge = (arrs) => { const o = new Uint8Array(arrs.reduce((n, a) => n + a.length, 0)); let i = 0; for (const a of arrs) { o.set(a, i); i += a.length; } return o; };
const fromHex = (h) => new Uint8Array(Buffer.from(h, 'hex'));
const toHex = (u) => Buffer.from(u).toString('hex');
const binaryStringToUint8Array = (s) => Uint8Array.from(s, (c) => c.charCodeAt(0));
const getMerkleTreePath = (vrfHash, revision) => merge([vrfHash.subarray(0, 28), new Uint8Array([revision >>> 24, revision >>> 18, revision >>> 8, revision])]);
const computeLeafValue = (content, minEpochID) => sha256(merge([sha256(content), new Uint8Array([minEpochID >>> 24, minEpochID >>> 16, minEpochID >>> 8, minEpochID])]));
const verifyNeighbors = (Neighbors, TreeHash, vrfHash, revision, leafValue = new Uint8Array(KT_LEN).fill(0), incompleteHashing = true) => {
  if (Neighbors.length !== KT_LEN * 8) throw new Error('Inconsistent number of neighbors');
  const key = getMerkleTreePath(vrfHash, revision);
  const emptyNode = new Uint8Array(KT_LEN);
  let startHashing = false;
  for (let i = Neighbors.length - 1; i >= 0; i--) {
    const n = Neighbors[i];
    if (incompleteHashing && !startHashing && n === null) continue;
    startHashing = true;
    const bit = (key[Math.floor(i / 8)] >>> (8 - (i % 8) - 1)) & 1;
    const neighbor = n === null ? emptyNode : fromHex(n);
    leafValue = sha256(bit === LEFT_N ? merge([neighbor, leafValue]) : merge([leafValue, neighbor]));
  }
  if (toHex(leafValue) !== TreeHash) throw new Error('Hash chain does not result in TreeHash');
};
const fx = JSON.parse(readFileSync(process.argv[2], 'utf8'));
for (const p of fx.Proofs) {
  const vrf = fromHex(p.VRFOutput);
  if (p.Content) {
    verifyNeighbors(p.Neighbors, fx.TreeHash, vrf, p.Revision, computeLeafValue(binaryStringToUint8Array(p.Content), p.MinEpochID), false);
  } else {
    verifyNeighbors(p.Neighbors, fx.TreeHash, vrf, p.Revision);
    if (p.Neighbors.slice(224).some((n) => n !== null)) throw new Error('Revision subtree is not empty');
  }
}
console.log(`ok: ${fx.Proofs.length} proofs verified by the client's code`);
