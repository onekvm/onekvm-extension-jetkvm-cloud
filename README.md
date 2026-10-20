# OneKVM JetKVM Cloud extension

`onekvm-extension-jetkvm-cloud` is an independent OneKVM cloud-provider plugin
that implements the device side of the JetKVM Cloud protocol. It keeps all
JetKVM-specific behavior outside the OneKVM Cloud Provider ABI and Core. The
generic PeerConnection, RTP/SRTP, and encoded-ring integration are provided by
Core's extension media API and contain no JetKVM-specific behavior.

The repository and executable keep the `jetkvm-cloud` name. The runtime
extension ID is `cloud-jetkvm`, so the OpenEmbedded/IPK package is named
`onekvm-extension-cloud-jetkvm` to satisfy the extension package namespace.

Phase 1 supports:

- official `https://api.jetkvm.com` / `https://app.jetkvm.com` endpoints and
  compatible custom HTTPS API/App origins;
- Google OIDC device adoption through a short-lived, single-use callback;
- a resident authenticated signaling WebSocket;
- H.264 WebRTC through Core's `video.webrtc` extension media endpoint, reusing
  Core's encoded AU ring and SRTP/CryptoDMA path; the plugin's Pion +
  `shm-ring-v1` implementation remains as a compatibility fallback for older
  Core versions;
- keyboard, absolute mouse, relative mouse, and vertical wheel input through
  JetKVM HID RPC;
- live USB gadget state from Linux UDC (`getUSBState` and `usbState` events);
- the H.264 codec queries and other minimum JetKVM JSON-RPC methods needed by
  the cloud device page.

Terminal, serial, audio, virtual media, firmware management, and JetKVM device
settings are intentionally not exposed in this milestone. Unsupported JSON-RPC
methods return `-32601`, and the capability list remains empty so the JetKVM UI
hides controls that OneKVM does not implement.

The current device-page compatibility surface is:

| Area | Implemented methods/events |
| --- | --- |
| Identity | `ping`, `getDeviceID`, `getLocalVersion` |
| Video | `getVideoState`, `videoInputState`, `getSupportedVideoCodecs`, `getVideoCodecPreference` |
| HID | `keyboardReport`, `keypressReport`, `absMouseReport`, `relMouseReport`, `wheelReport`, `getKeyboardLedState`, `getKeyDownState` |
| USB | `getUSBState`, `usbState` |
| Basic UI | `getDeviceCapabilities`, `getNetworkSettings` (hostname) |

Power control, network mutation, OTA, factory reset, SSH/TLS settings, virtual
media, serial, and terminal RPCs are deliberately rejected instead of reporting
false success.

## Security model

- Device identity is a persistent random `onekvm-...` identifier stored in the
  plugin's private data directory.
- Adoption state is random, expires after ten minutes, is stored only as a
  SHA-256 digest, and is consumed exactly once.
- The JetKVM `secretToken`, Google client ID, and the adopting user's verified
  Google `aud:sub` identity are atomically stored with mode `0600`.
- Every remote WebRTC offer carries a fresh Google ID token. The plugin verifies
  its signature, issuer, audience, expiry, and pinned `aud:sub` identity before
  opening media or HID access.
- Credentials are bound to one configured API origin and are never sent to a
  different endpoint. Endpoints must be clean HTTPS origins; there is no option
  to disable TLS validation.
- The adoption callback sends `no-store`, `no-referrer`, CSP, and frame-denial
  headers. Tokens are never accepted on the command line or written to logs.
- Its Unix socket is writable only by the extension owner and the
  `onekvm-extension` group used by Core; it is not world-accessible.
- OneKVM media and HID access still require the short-lived extension credential
  issued by Core and the manifest capabilities `video.webrtc` and `hid`.
  `video.encoded` is retained only for the old-Core compatibility path.
- The sandbox grants `AF_NETLINK` through the unprivileged `network-info`
  permission for the Pion compatibility path; the plugin does not receive
  `CAP_NET_ADMIN`, `CAP_NET_RAW`, or `/dev/net/tun`.

## Compatibility reference

The implementation was tested against the public protocol behavior in:

- `jetkvm/cloud-api` revision
  `6d5da4fa7a28d4c0fbd0134379761d1f5813d325`
- `jetkvm/kvm` revision
  `45fc4a9ac3800f67eb8d2ad2436c1b95ec81a398`

JetKVM and JetKVM Cloud are third-party projects. This plugin is not endorsed by
or affiliated with JetKVM. Compatibility with the hosted service is best effort;
self-hosted endpoints remain available if the hosted service changes its policy
toward third-party devices.

## Development

```sh
GOWORK=off go test ./...
GOWORK=off go test -race ./...
GOWORK=off go vet ./...
node --check web/page.js
```

Deployable IPKs must be built through `onekvm-distro` and its kas/OpenEmbedded
entrypoint. Build the OE target `onekvm-extension-cloud-jetkvm`; a host
`go build` is not a device deployment artifact.

## License

GPL-2.0-only. See `LICENSE`.
