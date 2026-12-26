# sw-env

`skywire svc se` writes config files for a test environment of Skywire
services and visors.

One config:

- `skywire svc se dmsg` for a dmsg server
- `skywire svc se visor` for a visor
- `skywire svc se setup` for a setup node

A whole environment:

- `skywire svc se --public` uses the public services, with 3 visors on localhost
- `skywire svc se --local` runs every service on localhost
- `skywire svc se --docker --network SKY001` runs every service in docker
  containers on that docker network
