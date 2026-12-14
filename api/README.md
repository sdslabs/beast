# API interface for beast

The Swagger specification is generated from handler annotations into
`api/docs/swagger.json`. It is not committed: `make build` and `make docs`
regenerate it automatically (and `make swagger` does so on demand), and the
resulting file is embedded into the binary, so `/api/docs/index.html` and
`/api/docs/doc.json` are served from it.

Regenerate it manually after changing routes, form fields, response schemas, or
authorization:

```sh
make swagger
```

The version of `swag` is pinned by the Makefile (`SWAG_VERSION`, default
`v1.16.4`); override the command with `SWAG=/path/to/swag` if needed.

On a running Beast server, open `/api/docs/index.html`. The generated spec is at
`/api/docs/doc.json`. In Swagger's authorization dialog, enter the complete
value `Bearer <token>` for protected operations. The
[authentication guide](../docs/APIAuth.md) describes how to get a token.

`make docs` builds the standalone Swagger page as `site/apidocs.html`. Use
Swagger on a running Beast server to send live requests.
