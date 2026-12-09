// @protontech/crypto imports "openpgp/lightweight", which the published
// openpgp fork does not export under Node. Proton's own SDK repository carries
// a patch that rewrites those imports to "openpgp"
// (config/js/patches/@protontech%2Fcrypto@2.2.0.patch); this does the same.
import { readFileSync, writeFileSync } from 'node:fs';

const base = new URL('./node_modules/@protontech/crypto/src/pmcrypto/', import.meta.url);
for (const file of ['openpgp.ts', 'pmcrypto.d.ts']) {
    const url = new URL(file, base);
    const before = readFileSync(url, 'utf8');
    const after = before.replaceAll('"openpgp/lightweight"', '"openpgp"');
    if (after !== before) {
        writeFileSync(url, after);
        console.log(`patched ${file}`);
    }
}
