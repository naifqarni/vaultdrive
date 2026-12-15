// Regenerates skl_webclient.json: node skl_webclient.mjs > skl_webclient.json
// Produces signed key lists exactly as Proton's web client does
// (packages/shared/lib/keys/signedKeyList.ts + @protontech/crypto signMessage).
import * as openpgp from 'openpgp' // @protontech/openpgp 6.3 (npm i openpgp@npm:@protontech/openpgp@6.3);
import { createHash } from 'node:crypto';

const sha256Fingerprints = (key) => key.getKeys().map((k) => {
  const v = k.keyPacket.version;
  if (v === 5 || v === 6) return k.getFingerprint();
  return createHash('sha256').update(k.keyPacket.writeForHash(v)).digest('hex');
});
const removeTrailingSpaces = (t) => t.split('\n').map((l) => l.replace(/[ \t]+$/, '')).join('\n');
async function sign(data, signingKeys) {
  const message = await openpgp.createMessage({ text: removeTrailingSpaces(data) });
  return openpgp.sign({ message, signingKeys, detached: true, format: 'armored',
    signatureNotations: [{ name: 'context@proton.ch', value: new TextEncoder().encode('key-transparency.key-list'), humanReadable: true, critical: false }] });
}
const { privateKey: v4 } = await openpgp.generateKey({ type: 'ecc', curve: 'curve25519Legacy', userIDs: [{ email: 'a@x.test' }], format: 'object' });
let v6 = null;
try {
  ({ privateKey: v6 } = await openpgp.generateKey({ type: 'pqc', userIDs: [{ email: 'a@x.test' }], format: 'object', config: { v6Keys: true } }));
} catch (e) { console.error('no pqc keygen:', e.message); }
const item = async (k, primary, flags) => ({ Primary: primary, Flags: flags, Fingerprint: k.getFingerprint(), SHA256Fingerprints: sha256Fingerprints(k) });
const out = {};
let data = JSON.stringify([await item(v4, 1, 3)]);
out.v4 = { PublicKey: v4.toPublic().armor(), Data: data, Signature: await sign(data, [v4]) };
if (v6) {
  data = JSON.stringify([await item(v4, 1, 3), await item(v6, 1, 3)]);
  out.both = { V4PublicKey: v4.toPublic().armor(), V6PublicKey: v6.toPublic().armor(), Data: data, Signature: await sign(data, [v4, v6]) };
}
process.stdout.write(JSON.stringify(out));
