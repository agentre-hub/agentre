import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import type { AddressInfo } from "node:net";

export type RecordedProbe = {
  kind: "http" | "ws";
  method: string;
  url: string;
};

/** Records every request a sandboxed page manages to get out. */
export async function startProbeServer() {
  const hits: RecordedProbe[] = [];
  const server = createServer((req: IncomingMessage, res: ServerResponse) => {
    hits.push({ kind: "http", method: req.method ?? "GET", url: req.url ?? "/" });
    res.writeHead(200, { "Content-Type": "text/plain" });
    res.end("leaked");
  });
  server.on("upgrade", (req, socket) => {
    hits.push({ kind: "ws", method: req.method ?? "GET", url: req.url ?? "/" });
    socket.destroy();
  });

  await new Promise<void>((resolve, reject) => {
    server.once("error", reject);
    server.listen(0, "127.0.0.1", () => resolve());
  });
  const addr = server.address() as AddressInfo;
  return {
    origin: `http://127.0.0.1:${addr.port}`,
    hits,
    close: () => new Promise<void>((resolve) => server.close(() => resolve())),
  };
}
