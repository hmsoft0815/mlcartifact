# Changelog

One line per change. IDs like `B-ARTI-20261210-01` refer to the maintainers'
internal tracker and can be ignored.

## 0.5.7 — 2026-12-10

Security release. Upgrade if the server is reachable from a network or stores
JSON files.

### Action required

| If you … | then … |
|---|---|
| run the server behind a reverse proxy on the same host | clients must send a token; if the proxy sets no `X-Forwarded-For` / `Forwarded` header, start the server with `-require-token-localhost` |
| validate tokens against Supabase (`-auth-endpoint`) | add `mlcartifact` to each user's `app_metadata.services`, or pass `-auth-service-name ""` |
| use `docker compose` | set `ARTIFACT_GRPC_TOKEN` |
| import the Go client | Go 1.26 or newer is required |

### Security

- Requests relayed by a reverse proxy on the same host were accepted without a token.
- Supabase users without `app_metadata.services` passed the service check.
- An auth endpoint answering `200` without a user ID let the caller choose any `user_id`.
- Artifact content shaped like metadata could redirect another user's virtual paths after a restart.
- The user ID `global` shared its virtual directory index with the global scope.
- Artifacts were world-readable on disk; now `0600` in `0700` directories. Existing directories keep their mode.
- The Connect/gRPC port accepted requests of unlimited size, and neither port had a header timeout.
- The Go client sent the bearer token unencrypted to `https://` addresses.
- Go 1.27.5 and updated modules fix 13 reachable vulnerabilities in `net/http`, HTTP/2 and `crypto/x509`.

### Fixed

- Storing an artifact deleted existing JSON artifacts whose content was an object such as `{}`.
- `list_artifacts` showed the content of JSON artifacts as extra entries.
- Artifacts named `*.json.json` could not be read or deleted.
- The Docker image did not build and listened on the container's loopback only.
