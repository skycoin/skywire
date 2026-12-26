# dmsg socks

A SOCKS5 proxy server and client that talk directly over dmsg, without skywire
routes. It is mainly a fallback to reach a remote machine, for example with ssh,
when routing does not work.

On the remote machine, allow only your own key:

```bash
skywire dmsg socks server --wl <client-pk>
```

On your machine:

```bash
skywire dmsg socks client --pk <server-pk> --sk <client-secret-key>
curl -x socks5h://127.0.0.1:1081 https://api.ipify.org
```

Both use dmsg port 1081 unless `--dport` says otherwise. Without `--sk` each
command makes a random key. Without `--wl` the server accepts everyone.

All flags are in the [command reference](../../../docs/skywire/dmsg/socks/README.md).
