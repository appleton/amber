/** Read old preferences without moving or deleting the old version's data. */
export function storedItem(storage: Pick<Storage, "getItem">, key: string): string | null {
  const current = storage.getItem(key);
  const legacy = key.replace(/^amber(?=[.:-])/, "camber");
  return current ?? (legacy === key ? null : storage.getItem(legacy));
}

/** Clear both spellings so sign-out and preference resets cannot revive old data. */
export function removeStoredItem(storage: Pick<Storage, "removeItem">, key: string): void {
  storage.removeItem(key);
  const legacy = key.replace(/^amber(?=[.:-])/, "camber");
  if (legacy !== key) storage.removeItem(legacy);
}
