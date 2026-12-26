# Running a visor in Docker

Running the visor itself in a container. To deploy the *deployment services*
(transport-discovery, route-finder, service-discovery, address-resolver,
setup-node, STUN) with Docker Compose, see
[Docker deployment](../deployment/DOCKER_DEPLOYMENT.md) instead.

The image does not generate a config when it starts. Generate one first, in a
folder of the host, so that the visor keeps its key when the container is
replaced.

## Generate a config

```bash
docker run --rm -v <YOUR_CONFIG_DIR>:/opt/skywire skycoin/skywire:test \
  cli config gen -i --hvaddr :8000 -o /opt/skywire/skywire-config.json
```

`-i` turns on the hypervisor web UI. It listens on `127.0.0.1` by default,
which the host cannot reach inside a container, so `--hvaddr :8000` is needed
with `-p` below. Leave both out for a visor without the web UI.

`-o` must name a file below `/opt/skywire`. A config written elsewhere is lost
with the container.

## Run the visor

```bash
docker run --rm -p 127.0.0.1:8000:8000 -v <YOUR_CONFIG_DIR>:/opt/skywire --name=skywire \
  skycoin/skywire:test visor -c /opt/skywire/skywire-config.json
```

`-p 127.0.0.1:8000:8000` publishes the web UI to the host only. Open
`http://127.0.0.1:8000` and create the admin account. Whoever opens a fresh
hypervisor first creates it, so do that before you publish the port to the
network with `-p 8000:8000`. See [hypervisor.md](hypervisor.md).

Run CLI commands against the visor inside its container:

```bash
docker exec skywire skywire cli visor info
```

## Change the config

Change a running visor with `skywire cli config set`, run as above. See
[config-runtime.md](config-runtime.md). To change the file of a stopped one,
for example to add a remote hypervisor:

```bash
docker run --rm -v <YOUR_CONFIG_DIR>:/opt/skywire skycoin/skywire:test \
  cli config update hv --add-pks <public-key> \
  -i /opt/skywire/skywire-config.json -o /opt/skywire/skywire-config.json
```

This uses `config gen` and not `skywire autoconfig`. There is no systemd unit
and no `/etc/skywire.conf` in the container, so nothing regenerates the config
later and your config folder is the durable record. See
[which one to use](configuration.md#which-one-autoconfig-or-config-gen).

## Build the image

```bash
make docker-build
```

That runs `docker/docker_build.sh prod`. `make docker-build-test` builds the
`:test` tag, which the [docker auto-pull](../packaging/auto-update.md) path
tracks. `:latest` is the newest release and `:test` the newest develop build.
Both targets compile skywire from its git repository, not from your checkout.
