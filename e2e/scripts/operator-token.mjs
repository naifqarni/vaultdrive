// Prints an operator API token (vdop_...) for the admin panel at ADMIN_URL, for specs that call the
// operator's API (org-onboarding). The panel has named operator accounts with an authenticator
// code (docs/admin.md, "Operators"); a fresh server lets the shared VAULTDRIVE_ADMIN_TOKEN set up
// the first one. This does what a person does in the panel: set up the account, enroll the
// authenticator, sign in, and make an API token.
//
//   node scripts/operator-token.mjs http://127.0.0.1:8097 <shared admin token> [name]
import { createHmac, randomBytes } from 'node:crypto';

const [adminURL, sharedToken, name = 'e2e'] = process.argv.slice(2);
if (!adminURL || !sharedToken) {
    console.error('usage: operator-token.mjs ADMIN_URL SHARED_TOKEN [NAME]');
    process.exit(2);
}

let cookie = '';
const call = async (method, path, body) => {
    const res = await fetch(`${adminURL}/${path}`, {
        method,
        headers: { 'X-Vaultdrive-Admin': '1', 'Content-Type': 'application/json', ...(cookie ? { Cookie: cookie } : {}) },
        body: body === undefined ? undefined : JSON.stringify(body),
    });
    const set = res.headers.getSetCookie?.() ?? [];
    if (set.length) {
        cookie = set.map((c) => c.split(';')[0]).join('; ');
    }
    const json = await res.json().catch(() => ({}));
    if (!res.ok) {
        throw new Error(`${method} ${path}: ${res.status} ${JSON.stringify(json)}`);
    }
    return json;
};

const base32 = (s) => {
    const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
    let bits = '';
    for (const ch of s.replace(/[\s=]/g, '').toUpperCase()) {
        bits += alphabet.indexOf(ch).toString(2).padStart(5, '0');
    }
    const out = [];
    for (let i = 0; i + 8 <= bits.length; i += 8) {
        out.push(parseInt(bits.slice(i, i + 8), 2));
    }
    return Buffer.from(out);
};
const totp = (secret, step) => {
    const counter = Buffer.alloc(8);
    counter.writeBigUInt64BE(BigInt(step));
    const h = createHmac('sha1', base32(secret)).update(counter).digest();
    const o = h[h.length - 1] & 15;
    return String((h.readUInt32BE(o) & 0x7fffffff) % 1e6).padStart(6, '0');
};

const password = randomBytes(18).toString('base64url');
const { SetupCode } = await call('POST', 'api/bootstrap', { Token: sharedToken, Name: name });
const { Secret } = await call('POST', 'api/enroll', { SetupCode, Password: password });
let step = Math.floor(Date.now() / 30000);
await call('POST', 'api/enroll/confirm', { SetupCode, Code: totp(Secret, step) });
// A code works once: sign in with the next one.
while (Math.floor(Date.now() / 30000) <= step) {
    await new Promise((r) => setTimeout(r, 1000));
}
step = Math.floor(Date.now() / 30000);
await call('POST', 'api/login', { Name: name, Password: password, Code: totp(Secret, step) });
// Making a token asks for the password and an unused code again: the next step's works.
const { Token } = await call('POST', 'api/tokens', { Label: 'e2e', Days: 1, Password: password, Code: totp(Secret, step + 1) });
process.stdout.write(Token);
