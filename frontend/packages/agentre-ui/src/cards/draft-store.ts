/** 宿主未注入 loadCardDraft / saveCardDraft 时的内存兜底草稿存储，避免滚动卸载丢失未提交编辑。 */
const inMemoryDrafts = new Map<string, Record<string, unknown>>();

export function readInMemoryCardDraft(
  key: string,
): Record<string, unknown> | undefined {
  const existing = inMemoryDrafts.get(key);
  return existing ? { ...existing } : undefined;
}

export function writeInMemoryCardDraft(
  key: string,
  values: Record<string, unknown> | null,
): void {
  if (values === null) {
    inMemoryDrafts.delete(key);
    return;
  }
  inMemoryDrafts.set(key, { ...values });
}

export function clearInMemoryCardDrafts(): void {
  inMemoryDrafts.clear();
}
