# Security Policy

Please do not report security vulnerabilities in a public issue.

Use GitHub's private vulnerability reporting for this repository:

https://github.com/grtn91/silo-plugins-requests-holyarrs/security/advisories/new

## How the plugin handles secrets

- The HolyArrs API key is stored by Silo's connection management, passed to the
  plugin per call, and sent to HolyArrs only as the `X-Api-Key` header.
- The plugin stores nothing on disk and keeps no state between calls.
- The plugin never logs the API key, and messages it returns to Silo are built
  from HolyArrs' JSON `error` field or a fixed description, never from raw
  response bodies, headers or URLs with credentials.
- TLS certificate validation is always on (the SDK's default HTTP client).
- Base URLs with embedded credentials, a query or a fragment are rejected.
