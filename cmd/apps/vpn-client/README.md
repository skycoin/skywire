# vpn-client

`vpn-client` sends all internet traffic of the machine through a
[vpn-server](../vpn-server/README.md) on another visor.

```bash
skywire cli vpn list
skywire cli vpn start --pk <server-pk>
skywire cli vpn status
skywire cli vpn stop
```

The visor needs root for this, or `CAP_NET_ADMIN` on Linux, because the client
creates a TUN interface and changes the routing table. While it runs, a site
such as `https://api.ipify.org` shows the address of the server.

To connect whenever the visor starts, set the server and `auto_start` in the
visor config. The server key is `--srv` here, and `--pk` on the command line.

```json
{
  "name": "vpn-client",
  "args": ["--srv", "<server-pk>", "--killswitch"],
  "auto_start": true,
  "port": 43
}
```

`--killswitch` keeps the internet blocked while the client reconnects, and
`--dns <address>` sets the DNS server of the tunnel. `skywire app vpn-client
--help` lists the rest.

See [docs/vpn/client.md](../../../docs/vpn/client.md) for the user guide.
