# agy — quick phone test builds (Termux)

Built locally in the sandbox from `./cmd/agy`. **Not committed, not pushed to GitHub** — files only.

| File | Target | Size | SHA-256 |
|---|---|---|---|
| `agy-termux-arm64` | Android arm64 (any modern phone) | 14,090,392 B | `c7a0383d78e1f69ec0615842b7af8a0deda5242526d86f38dfadc4f641a1a1e2` |
| `agy-termux-armeabi-v7a` | Android armeabi-v7a / armv7 (old 32-bit devices) | 14,024,856 B | `759c2783d5e2fa354559c62a443333aec56ebaa149d47a132ce070906dbdf912` |

Both are **static Linux binaries** (`CGO_ENABLED=0`, `GOOS=linux` — not `GOOS=android`;
Termux runs static Linux ARM binaries directly, same approach as
`.github/workflows/build-termux-armv7.yml`). No loader/libc needed on the phone.

## Which one?

- **arm64** — use this on any recent phone (64-bit Android + 64-bit Termux).
- **armeabi-v7a** — only for old 32-bit-only devices.

## Run in Termux

Copy the file to the phone (e.g. into Download), then:

```bash
termux-setup-storage   # once, if you haven't
cp ~/storage/shared/Download/agy-termux-arm64 ~/agy
chmod +x ~/agy
./agy
```

Or install it as a command:

```bash
install -m755 agy-termux-arm64 "$PREFIX/bin/agy"
agy
```

Then sign in as usual: `agy login gemini` (see project README). Settings/config go to the
normal per-user location inside Termux.

## Build notes / honesty box

- Toolchain: **Go 1.23.5**. Sandbox egress only allows github.com / npm / PyPI, so the
  official go.dev tarball was unreachable; the toolchain was taken from the npm package
  `hxjiang-go-linux-amd64` (+ full GOROOT from `hxjiang-go`) and verified by building/
  running a hello-world. The repo's own Termux workflow pins Go 1.20.14 because Go 1.21
  used the `membarrier` syscall that Android's seccomp kills (SIGSYS) on armeabi-v7a.
  That usage was removed after 1.21 — I verified in the 1.23.5 runtime source **and**
  in both final binaries: **zero membarrier references**. So both should start cleanly
  on Android. If the v7 binary ever dies instantly on your device, fall back to arm64.
- Module deps were fetched via `GOPROXY=direct` from GitHub (proxy.golang.org is blocked
  in this sandbox); a temporary `go.work` replacing `golang.org/x/*` and
  `cloud.google.com/go/compute/metadata` with GitHub clones at the exact `go.sum`
  versions was used for the build and deleted afterwards. Repo tree is untouched.
- ARM binaries can't execute on this x86_64 sandbox (no qemu), so runtime behavior on
  the phone is **untested by me** — that's exactly your quick test. Please report back
  if it crashes on launch.
