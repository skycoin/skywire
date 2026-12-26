# dmsg-server

`skywire dmsg server start --config <file>` runs a dmsg server and
`skywire dmsg server config gen` makes its config. The
[command reference](../../../docs/skywire/dmsg/server/README.md) has the flags.

## Endpoints

The health server listens on port `:8082`. `health_endpoint_address` in the config changes that.

### GET health

Returns the build and the start time of the server.

> `GET /health`

**RESPONSE**

Possible Status Codes:

- Success (200)

  - Header:

    ```
    Content-Type: application/json
    ```

  - Body:

    > JSON.
    ```json
    {
      "build_info":{
        "version":"f43904c",
        "commit":"f43904c48981cf89e9e3066a942bf148b1412694",
        "date":"2021-08-26T09:53:40Z"
      },
      "started_at":"2021-08-26T15:24:15.485148635+05:30"
    }
    ```
