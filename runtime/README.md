# Node runtime

gooddy-acp is a plain Node program, so it runs on the Node the machine already
has. `runtime/` holds a **fallback** copy for a machine where that Node is
missing or older than 20 — nothing here is used when a suitable system Node
exists.

| File | Size | Role |
|---|---|---|
| `node.exe` | ~89 MB | Fallback runtime. Created on demand, ignored by git. |
| `node.tar.gz` | ~33 MB | Optional offline payload. Only if you ship one yourself. |

## Which Node the provider uses

`resolveNode()` (`src/runtime.js`) picks the first of:

1. the system Node that runs `setup`, when it is **v20 or newer** — the normal
   case, and the path `setup` writes into `providers[].acp.command`;
2. `runtime/node.exe`, when it already exists;
3. a `runtime/node.tar.gz` shipped next to the provider, unpacked with the
   `tar.exe` of Windows 10/11;
4. the Node that runs the process, as a last resort.

Only step 1 is needed on an ordinary machine. `runtime/node.exe` is created
when steps 1 and 3 cannot answer: `gooddy-acp setup --download-runtime`,
`gooddy-acp runtime`, or `install.cmd -Portable`.

## Getting the fallback

```powershell
bin\ensure-runtime.cmd                  # downloads, unpacks, then starts the agent
node bin\gooddy-acp.js runtime           # downloads and unpacks only
node bin\gooddy-acp.js runtime --force   # re-downloads a fresh copy
```

The official build comes from
`https://nodejs.org/dist/<version>/node-<version>-win-x64.zip`
(`GOODDY_NODE_VERSION`, default `v24.20.0`). It is unpacked with `tar.exe` and
the archive is deleted afterwards, so only `node.exe` stays on disk.

Build an offline payload with `npm run runtime` on a machine that has the Node
version you want to ship.

## Size

The provider needs Node APIs (`fs`, `child_process`, `http`, `WebSocket`,
`crypto`) and a real browser engine over DevTools. A compatible runtime is tens
of megabytes; the launcher plus `src/runtime.js` are a few kilobytes. A truly
few-megabyte build would require a different runtime and a rewrite of the
provider.

## Verified

- `node -v` on this machine reports `v24.20.0` (`C:\Program Files\nodejs\node.exe`)
  and the live `config.yaml` starts the provider with that path.
- `runtime\node.exe -v` with `PATH=C:\Windows\System32;C:\Windows` reports
  `v24.20.0`, so the fallback copy does not depend on a system Node.
- Deleting `runtime\node.exe` and running `node bin\gooddy-acp.js runtime`
  downloads the official archive, unpacks it with `tar.exe` and leaves a working
  `node.exe` behind.
