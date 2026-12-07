# E6: passphrase-based encryption of a small secret file

Collected 2026-12-03 by fetching primary sources. Each fact carries the URL fetched. Fetches went through a summarising fetch tool, so quotes are as the tool returned them; "not verified" marks what I could not fetch or confirm. Nothing here was executed locally (no interop test run).

## 1. age

### Version, licence, dependencies
- Latest release v1.4.0, 01 Dec (year not shown on the page; pkg.go.dev says Dec 1, 2026): https://github.com/FiloSottile/age/releases/tag/v1.4.0 and https://pkg.go.dev/filippo.io/age
- Previous: v1.3.2 (29 Aug), v1.3.1 (28 Dec), v1.3.0 (27 Dec), v1.2.1 (18 Dec); years not stated on page: https://github.com/FiloSottile/age/releases
- Licence BSD-3-Clause: https://pkg.go.dev/filippo.io/age
- go.mod at tag v1.4.0: `go 1.25.0`, `toolchain go1.27.0` (release build version). Requires filippo.io/edwards25519 v1.2.0, filippo.io/hpke v0.4.0, filippo.io/nistec v0.0.4, golang.org/x/crypto v0.55.0, golang.org/x/sys v0.47.0, golang.org/x/term v0.45.0. Test-only: c2sp.org/CCTV/age, github.com/rogpeppe/go-internal v1.16.0, golang.org/x/tools v0.49.0 (indirect): https://raw.githubusercontent.com/FiloSottile/age/v1.4.0/go.mod
- v1.4.0 notes: post-quantum keys by default in age-keygen; legacy-recipient Go functions deprecated; armor reader limits line length; encryption refuses more than 1024 recipients; decryption allocates less memory per chunk: https://github.com/FiloSottile/age/releases/tag/v1.4.0
- v1.3.2 notes: "a wide range of fixes and hardening improvements"; rejects oversized headers: https://github.com/FiloSottile/age/releases/tag/v1.3.2

### Spec (C2SP age.md)
All from https://github.com/C2SP/C2SP/blob/main/age.md (I did not fetch age-encryption.org/v1 itself).
- scrypt stanza: three arguments, `scrypt`, base64 salt, decimal work factor. Example `-> scrypt ajMFur+EJLGaohv/dLRGnw 18`.
- Salt: 16 bytes from a CSPRNG, new per stanza and per file.
- Work factor: base-2 log of scrypt N, decimal.
- Wrap key: scrypt with r=8, p=1, dkLen=32, salt input `"age-encryption.org/v1/scrypt" || salt`, passphrase as password. File key encrypted with ChaCha20-Poly1305 under that key, nonce 12 zero bytes; stanza body exactly 32 bytes.
- "An scrypt stanza, if present, MUST be the only stanza in the header." Identities MUST reject headers with scrypt plus any other stanza.
- "The identity implementation SHOULD apply an upper limit to the work factor." No value given.
- Header MAC: HMAC-SHA-256 over the header through the `---` mark; key = HKDF-SHA-256(file key, empty salt, info "header"); base64 after `--- `.
- Payload: 16 random-byte nonce at start; key = HKDF-SHA-256(file key, salt = payload nonce, info "payload"); ChaCha20-Poly1305 in 64 KiB chunks; chunk nonce = 11-byte big-endian counter plus final-flag byte (0x01 on last chunk). Streaming decryption MUST error if the end is reached without a successfully decrypted final chunk.
- Armor: strict PEM (RFC 7468 section 3), label `AGE ENCRYPTED FILE`, base64 with `=` padding.
- The spec says nothing on passphrase strength.

### Go library API (filippo.io/age v1.4.0)
Docs: https://pkg.go.dev/filippo.io/age ; source: https://raw.githubusercontent.com/FiloSottile/age/v1.4.0/scrypt.go
- `NewScryptRecipient(password string) (*ScryptRecipient, error)`; `NewScryptIdentity(password string) (*ScryptIdentity, error)`.
- `(*ScryptRecipient).SetWorkFactor(logN int)`: 2^logN, call before `Wrap`. Source default `workFactor: 18`, comment "1s on a modern machine". Panics outside 1 to 30.
- `(*ScryptIdentity).SetMaxWorkFactor(logN int)`: caps work on decrypt, call before `Unwrap`. Docs: "If SetMaxWorkFactor is not called, a fairly high default is used, which might not be suitable for systems processing untrusted files." Source default `maxWorkFactor: 22`, comment "15s on a modern machine". Panics outside 1 to 30. Over the cap the error is `scrypt work factor too large: %v`. So a hostile file is bounded by calling `SetMaxWorkFactor` (for example 18 or lower for files this server wrote itself); default still allows 2^22.
- `Encrypt(dst io.Writer, recipients ...Recipient) (io.WriteCloser, error)`: caller must `Close` to flush the last chunk. `Decrypt(src io.Reader, identities ...Identity) (io.Reader, error)`.
- Wrong passphrase: the identity returns `fmt.Errorf("%w: incorrect passphrase", ErrIncorrectIdentity)`; `ErrIncorrectIdentity` text is "incorrect identity for recipient block". `Decrypt` returns `*NoIdentityMatchError` whose `Errors` field holds the Unwrap errors (docs). That a wrong passphrase surfaces as NoIdentityMatchError wrapping this is inferred from the two docs, not run.
- Other errors in source: "an scrypt recipient must be the only one"; "file is not passphrase-encrypted" (ErrIncorrectIdentity).
- Docs: "If a ScryptRecipient is used, it must be the only recipient for the file: it can't be mixed with other recipient types and can't be used multiple times for the same file." Docs also say it is "not recommended for automated systems."
- Docs give no passphrase-strength criteria.

### Armor package (filippo.io/age/armor)
https://pkg.go.dev/filippo.io/age/armor
- `Header = "-----BEGIN AGE ENCRYPTED FILE-----"`, `Footer = "-----END AGE ENCRYPTED FILE-----"`.
- `NewWriter(dst io.Writer) io.WriteCloser`, `NewReader(r io.Reader) io.Reader`. Close the age writer before the armor writer. 64-character lines, no headers, strict base64. Error type `armor.Error` since v1.1.0.

### Security review status
- No published third-party audit or formal analysis found. Searches (web, "audit", "formal verification", "Tamarin", eprint) returned none; the README has no audit statement: https://raw.githubusercontent.com/FiloSottile/age/main/README.md. Treat as "none found", not "none exist".
- What exists: the CCTV test vectors (c2sp.org/CCTV/age, a test dependency in go.mod); a 2019 critique by Neil Madden, https://neilmadden.blog/2019/12/30/a-few-comments-on-age (fetched only as a search snippet via https://hn.jakechampion.name/reader/https://neilmadden.blog/2019/12/30/a-few-comments-on-age; content not verified) and the author's reply thread https://groups.google.com/g/age-dev/c/r-gwwcN3L-0 (snippet only). The author's blog on authentication: https://words.filippo.io/age-authentication/ (snippet only).
- What the author says about audits: not found; not verified.
- Passphrase strength discussion: https://github.com/FiloSottile/age/discussions/571. A user argued age passphrases fall short of NIST SP 800-63B and user-chosen ones could be brute-forced. Maintainer: does not design around external requirements unless compliance is a goal; secret salts pointless; open to strength checks in the CLI, not in the spec ("commonly used" is hard to define).

### Advisories
- One published advisory on https://github.com/FiloSottile/age/security/advisories: GHSA-32gq-x56h-299c (18 Dec 2024, Moderate): plugin name with a path separator can execute an arbitrary binary via the age CLI or `plugin.NewIdentity`, `NewIdentityWithoutData`, `NewRecipient`. Affected `filippo.io/age/plugin` below 1.2.1; fixed in 1.2.1; CWE-25. Does not touch scrypt/passphrase code. https://github.com/FiloSottile/age/security/advisories/GHSA-32gq-x56h-299c

### Stock CLI
- README: "Files can be encrypted with a passphrase by using `-p/--passphrase`." "By default age will automatically generate a secure passphrase." "Passphrase protected files are automatically detected at decrypt time." https://raw.githubusercontent.com/FiloSottile/age/main/README.md
- Autogeneration (cmd/age/age.go at v1.4.0): prompt "Enter passphrase (leave empty to autogenerate a secure one):"; empty input yields ten `randomWord()` values joined by `-`, printed to the terminal as "using autogenerated passphrase". Word list and entropy not seen. https://raw.githubusercontent.com/FiloSottile/age/v1.4.0/cmd/age/age.go
- Decrypt prompt "Enter passphrase:". The CLI creates `age.NewScryptIdentity(pass)` in encrypted_keys.go without `SetMaxWorkFactor`, so the CLI uses the library default of 2^22: https://raw.githubusercontent.com/FiloSottile/age/v1.4.0/cmd/age/encrypted_keys.go
- Terminal only: yes. internal/term opens `/dev/tty` (CONIN$ on Windows), falls back to stdin only if it is a terminal, else fails with `standard input is not a terminal, and /dev/tty is not available: %v`. No env var for the passphrase was seen. https://raw.githubusercontent.com/FiloSottile/age/v1.4.0/internal/term/term.go ; file header comment: "Anything that requires user interaction goes to the terminal" (https://raw.githubusercontent.com/FiloSottile/age/v1.4.0/cmd/age/tui.go)
- Can `age -d` open a library-made passphrase file? By format: the spec is the same format and the CLI uses the same library; I did not run it. Not verified by test. The user types the passphrase at a terminal (or `/dev/tty`); it cannot be piped.
- Packages: `apt install age` (Debian 12+, Ubuntu 22.04+), `brew install age`, `winget install --id FiloSottile.age`, prebuilt binaries: README URL above.

## 2. JavaScript implementation (typage, npm `age-encryption`)
- Exists. Latest 0.3.1, published 2026-08-28; BSD-3-Clause; deps @scure/base, @noble/curves, @noble/hashes, @noble/ciphers, @noble/post-quantum. https://registry.npmjs.org/age-encryption and https://registry.npmjs.org/age-encryption/latest . Earlier 0.1.5 on 2023-11-03.
- Passphrase support: README shows `setPassphrase()` (Encrypter) and `addPassphrase()` (Decrypter) and `setScryptWorkFactor(12)`; describes itself as "a TypeScript implementation of the age file encryption format". https://github.com/FiloSottile/typage . A browser could therefore encrypt and decrypt passphrase files. Maximum work factor on decrypt: not stated on the page. Audit statement: none. npm page itself returned 403.

## 3. Alternatives

| Option | Standard file a stock tool opens | Maintained Go library |
|---|---|---|
| OpenPGP symmetric | yes, `gpg -c` | ProtonMail/go-crypto yes; x/crypto/openpgp no |
| PKCS#8 / PBES2 | partly, see below | stdlib has no PBES2 encrypt |
| JWE PBES2 | a token, not a file tool | go-jose yes |
| libsodium secretstream | no | libsodium bindings exist, not checked |
| restic/borg-style | custom, no | n/a |

### OpenPGP symmetric
- Deprecation notice of golang.org/x/crypto/openpgp: "Deprecated: this package is unsafe by design, and has numerous known security issues." "It is not maintained, and should not be used." "New applications should consider a more focused, modern alternative to OpenPGP for their specific task." Links GO-2026-5932; suggests github.com/ProtonMail/go-crypto/openpgp. https://pkg.go.dev/golang.org/x/crypto/openpgp
- ProtonMail/go-crypto/openpgp v1.5.2 (Sep 25, 2026), BSD-3-Clause; `SymmetricallyEncrypt(ciphertext io.Writer, passphrase []byte, hints *FileHints, config *packet.Config)` "acts like gpg -c". https://pkg.go.dev/github.com/ProtonMail/go-crypto/openpgp
- ProtonMail/gopenpgp v3.5.2 (Sep 30, 2026), MIT; `EncryptionHandleBuilder.Password` for password encryption; RFC 9580 partly visible (v6 session keys, AEAD flag); S2K parameters not stated. https://pkg.go.dev/github.com/ProtonMail/gopenpgp/v3/crypto (only first half of page read)
- RFC 9580: Argon2 S2K (ID 4) "RECOMMENDED" and only valid with AEAD; Iterated and Salted "MAY be used if care is taken to use a high octet count and a strong passphrase"; Simple S2K MUST NOT be generated (section 3.7.2). https://www.rfc-editor.org/rfc/rfc9580.html (v6 SKESK / v2 SEIPD bodies not read)
- Whether stock gpg decrypts RFC 9580 (Argon2/AEAD) output: not verified.

### PKCS#8 / PBES2 (RFC 8018)
- RFC 8018 (Jan 2017, Informational): PBES2 = PBKDF2 plus an encryption scheme; "recommended for new applications"; min 1,000 iterations (follows SP 800-132); salt at least 8 octets. https://www.rfc-editor.org/rfc/rfc8018.html
- This encrypts a key or small blob in ASN.1 (`openssl pkcs8`, `openssl enc -pbkdf2` style); PBKDF2 only, no memory hardness. Go library for generic PBES2 file encryption: not verified.

### JWE with PBES2 (RFC 7518 section 4.8)
- Algorithms PBES2-HS256+A128KW, HS384+A192KW, HS512+A256KW; salt at least 8 octets; "A minimum iteration count of 1000 is RECOMMENDED." https://www.rfc-editor.org/rfc/rfc7518.html#section-4.8
- go-jose v4.1.9 (Nov 5, 2026), Apache-2.0. `PBES2Count` default 100000, random 128-bit salt. No maximum p2c documented; `DecryptMulti` warns "Calling DecryptMulti() with PBES2 enabled can result in excessive CPU work." (so a hostile p2c is a DoS risk). https://pkg.go.dev/github.com/go-jose/go-jose/v4 . Payload is a compact JWE token, not a file format with a stock decrypt tool (not verified beyond the library).

### libsodium secretstream / pwhash
- secretstream: XChaCha20-Poly1305-based stream; the page defines no container format and says the header must be stored before the messages; its file example is "sample application code". https://libsodium.gitbook.io/doc/secret-key_cryptography/secretstream . So no stock tool. pwhash page not fetched.

### restic / borg
- Custom formats; not fetched, not verified. Listed only as custom.

### OWASP numbers (password storage, not file encryption)
https://cheatsheetseries.owasp.org/cheatsheets/Password_Storage_Cheat_Sheet.html . The sheet's stated purpose is storing passwords for authentication.
- Argon2id minimums: m=47104 KiB t=1 p=1; m=19456 t=2 p=1; m=12288 t=3 p=1; m=9216 t=4 p=1; m=7168 t=5 p=1.
- scrypt minimums (r=8): N=2^17 p=1; 2^16 p=2; 2^15 p=3; 2^14 p=5; 2^13 p=10.
- PBKDF2-HMAC-SHA256 600,000; SHA512 220,000; SHA1 1,400,000 (legacy). FIPS-140: PBKDF2 at 600,000 or more.
- Comparison: age's default N=2^18, r=8, p=1 exceeds OWASP's scrypt minimum of N=2^17 (same r, p). Both are tuned for a server verifying logins, a different threat from an offline attack on a stolen file.
- NIST SP 800-132 (the PBKDF2 source RFC 8018 follows): not fetched.

## 4. Passphrase guidance
- NIST SP 800-63B (the 800-63-4 draft/final text at https://pages.nist.gov/800-63-4/sp800-63b.html), section 3.1.1.2 Password Verifiers: single-factor passwords SHALL be at least 15 characters (item 1); multi-factor-only passwords at least 8; verifiers SHOULD permit at least 64 characters (item 2); SHALL NOT impose composition rules (item 5); SHALL check against a blocklist of commonly used or compromised passwords. This section is about authentication verifiers, not file encryption; only the first third of the page was read.
- age CLI: when the user enters none, it generates ten words joined by `-` (source above). The library does no strength checking (docs above).
