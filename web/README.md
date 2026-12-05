# Flick Web

SvelteKit frontend for Flick.

## Commands

Install dependencies:

```sh
pnpm install
```

Run local checks:

```sh
pnpm check
pnpm lint
pnpm test
pnpm build
```

Start the development server:

```sh
pnpm dev
```

## Boundary

Browser code owns plaintext, passphrases, and derived keys. API requests must
contain ciphertext and safe metadata only.
