# cryptovectors

Generates `internal/cryptocompat/testdata/vectors.json` by running Proton's
own client crypto code (`@protontech/crypto` for SRP and OpenPGP, and the
crypto layer of `@protontech/drive-sdk`). See `docs/crypto.md`, section 12.

```
npm install        # also applies the same import patch Proton's SDK repo uses
npm run generate
```

Requires Node 22+. `@protontech/crypto` is GPL-3.0; it is only installed as a
dev tool here and none of its code is copied into this repository. The
generated vectors are test data.
