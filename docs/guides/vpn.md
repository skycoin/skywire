# Using the Skywire VPN

The following documentation exists for VPN server / client setup and usage:
- [Setup the Skywire VPN](https://github.com/skycoin/skywire/wiki/Skywire-VPN-Client)
- [Setup the Skywire VPN server](https://github.com/skycoin/skywire/wiki/Skywire-VPN-Server)
- [Package Installation Guide](https://github.com/skycoin/skywire/wiki/Skywire-Package-Installation)

VPN client and server permissions are documented separately in
[permissions.md](permissions.md).

An example using the VPN with `skywire cli`:

```
skywire cli vpn list
```
This will query the service discovery for a list of VPN server public keys:
`dmsg://0204890f9def4f9a5448c2e824c6a4afc85fd1f877322320898fafdf407cc6fef7:80/api/services?type=vpn`

Sample output:
```
02836f9a39e38120f338dbc98c96ee2b1ffd73420259d1fb134a2d0a15c8b66ceb
0289a464f485ce9036f6267db10e5b6eaabd3972a25a7c2387f92b187d313aaf5e
03cad59c029fc2394e564d0d328e35db17f79feee50c33980f3ab31869dc05217b
02cf90f3b3001971cfb2b2df597200da525d359f4cf9828dca667ffe07f59f8225
03e540ddb3ac61385d6be64b38eeef806d8de9273d29d7eabb8daccaf4cee945ab
...
```

Select a key and start the VPN with:
```
skywire cli vpn start <public-key>
```

View the status of the VPN:
```
skywire cli vpn status
```

Check your IP address with [ip.skywire.dev](https://ip.skywire.dev).

_Note: ip.skycoin.com will only show your real IP address, not the IP
address of the VPN connection._

Stop the VPN:
```
skywire cli vpn stop
```

The killswitch blocks other traffic when the VPN connection drops. Set
`VPNKS=true` in skywire.conf and run `skywire autoconfig`, or on a running
visor:

```
skywire cli visor app arg killswitch vpn-client true
```

[client.md](../vpn/client.md) covers the client in full, and
[the server page](../vpn/README.md) covers running a server.

## Reaching the devices at home

A VPN server keeps its clients out of its own local network by default. To reach the
devices at home from outside, set up the server on a Linux machine there, let only your
own keys in, and turn that protection off:

    sudo skywire autoconfig --vpnserver --vpnwl <pk>,<pk> --secure false

Do not leave out `--vpnwl`. Without it anybody on the network can use the server and
reach the devices at home. Releases up to v1.3.143 ignore `--secure false`. There, also
run `skywire cli visor app arg secure vpn-server false` and
`skywire cli visor app restart vpn-server`.

A device at home then answers at its normal address, as long as the network the client
is in uses other addresses. For one or two services a port forward is enough, see
[skynet](skynet.md).
