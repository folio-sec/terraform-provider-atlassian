# Atlassian API Access specification

`upstream.json` is an unmodified copy of Atlassian's published API Access
specification:

https://dac-static.atlassian.com/cloud/admin/api-access/swagger.v3.json

The generator intentionally includes only the operations currently used by the
provider. Do not edit generated clients directly. Update the vendored
specification or generator configuration, then run:

```sh
make generate/api-client/api-access
```
