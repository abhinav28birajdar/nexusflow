import { mkdir, copyFile, writeFile } from "node:fs/promises";
await mkdir("dist/docs", { recursive: true });
for (const file of [
  "swagger-ui-bundle.js",
  "swagger-ui.css",
  "LICENSE",
  "NOTICE",
])
  await copyFile("node_modules/swagger-ui-dist/" + file, "dist/docs/" + file);
await writeFile(
  "dist/docs/index.html",
  '<!doctype html><title>NexusFlow API</title><link rel="stylesheet" href="swagger-ui.css"><div id="docs"></div><script src="swagger-ui-bundle.js"></script><script src="init.js"></script>',
);
await writeFile(
  "dist/docs/init.js",
  "SwaggerUIBundle({dom_id:'#docs',url:'/api/v1/openapi.yaml',validatorUrl:null,requestInterceptor:r=>{r.headers['X-Nexusflow']='1';return r}})",
);
