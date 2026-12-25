import type { SurfacePlugin, SurfacesPort } from "./port";
import type { SurfacePluginEntry } from "./registry";

type Entry = SurfacePluginEntry<SurfacePlugin>;

/**
 * 按内容哈希缓存界面文件：同一份内容同时只取一次，取到后留在内存。失败不留，下次再取。
 */
class SurfaceFiles {
  private readonly pending = new Map<string, Promise<ArrayBuffer>>();
  private readonly pages = new Map<string, string>();

  constructor(private readonly port: SurfacesPort) {}

  load(plugin: Entry, hash: string): Promise<ArrayBuffer> {
    const known = this.pending.get(hash);
    if (known) return known;
    const loading = (async () => this.port.loadFile(plugin, hash))();
    this.pending.set(hash, loading);
    loading.catch(() => this.pending.delete(hash));
    return loading;
  }

  /** 已经取到的入口网页；没有取到为 undefined。 */
  cachedPage(hash: string): string | undefined {
    return this.pages.get(hash);
  }

  async loadPage(plugin: Entry): Promise<string> {
    const { entryHash } = plugin;
    const data = await this.load(plugin, entryHash);
    const page =
      this.pages.get(entryHash) ?? new TextDecoder("utf-8").decode(data);
    this.pages.set(entryHash, page);
    return page;
  }
}

const filesByPort = new WeakMap<SurfacesPort, SurfaceFiles>();

export function surfaceFilesOf(port: SurfacesPort): SurfaceFiles {
  let files = filesByPort.get(port);
  if (!files) {
    files = new SurfaceFiles(port);
    filesByPort.set(port, files);
  }
  return files;
}
