/** collapseDirChain 的一个子项：目录还是文件、以及继续探测下一层要用的 cursor。 */
export type ChainEntry<C> = { name: string; isDir: boolean; cursor: C };

export type ChainResult<C> = {
  /** 链上每一段的名字，含链首与链尾（链长 1 时就是未压缩的单段名）。 */
  names: string[];
  /** 链尾（最后一段已确认属于链的目录）的 cursor。 */
  cursor: C;
  /**
   * 链尾目录的直接子项；`null` 表示链尾这一层还未知（目录模式尚未加载到这一
   * 层）——由调用方决定要不要去取，本函数不因为探测链而触发任何加载。
   */
  children: Array<ChainEntry<C>> | null;
};

/**
 * collapseDirChain 是「目录树的链压缩」唯一的判定规则：从 startCursor 开始，
 * 只要当前段「已知且恰好一个子项、该子项是目录、没有直接子文件」，链就吸收那个
 * 子目录继续往下探；否则（子项未知，或有文件，或有 0/多个子项）链在当前段落
 * 终止，当前段落连同它已知的子项（可能是 null）一起作为链尾返回。
 */
export function collapseDirChain<C>(
  startName: string,
  startCursor: C,
  childrenOf: (cursor: C) => Array<ChainEntry<C>> | null,
): ChainResult<C> {
  const names = [startName];
  let cursor = startCursor;
  for (;;) {
    const children = childrenOf(cursor);
    if (children === null) return { names, cursor, children: null };
    if (children.length !== 1 || !children[0].isDir) {
      return { names, cursor, children };
    }
    names.push(children[0].name);
    cursor = children[0].cursor;
  }
}
