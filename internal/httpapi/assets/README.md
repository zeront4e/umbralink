Vendored Swagger UI assets
==========================

Source: `swagger-ui-dist` 5.36.0 (https://www.npmjs.com/package/swagger-ui-dist),
served entirely from the embedded binary so `/api/docs` works offline.

Files copied unchanged from the package: `swagger-ui.css`,
`swagger-ui-bundle.js`, `swagger-ui-standalone-preset.js`, `LICENSE` (Apache-2.0).

`index.html` and `swagger-initializer.js` are umbralink's own page shell. The
initializer points Swagger UI at `/api/openapi.json`, disables the external
validator and does not persist the bearer token in browser storage.
