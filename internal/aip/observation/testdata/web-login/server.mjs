import http from "node:http";
import { readFile } from "node:fs/promises";
import { fileURLToPath } from "node:url";

const host = "127.0.0.1";
const port = Number(process.env.PORT || "4312");
const page = await readFile(fileURLToPath(new URL("./index.html", import.meta.url)));

const server = http.createServer((request, response) => {
  if (request.url === "/api/session" && request.method === "POST") {
    response.writeHead(200, { "content-type": "application/json" });
    response.end(JSON.stringify({ status: "accepted" }));
    return;
  }
  if (request.url === "/login" || request.url === "/") {
    response.writeHead(200, { "content-type": "text/html; charset=utf-8" });
    response.end(page);
    return;
  }
  response.writeHead(404, { "content-type": "text/plain; charset=utf-8" });
  response.end("not found");
});

server.listen(port, host, () => {
  console.log(`fixture ready at http://${host}:${port}`);
});
