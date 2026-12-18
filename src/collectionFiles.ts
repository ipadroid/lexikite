import { accountID, apiFile } from "./db";
import { sync } from "./repository";
import type { Collection } from "./types";

export async function exportCollection(collection: Collection, isPublic: boolean, format: "xlsx" | "csv") {
  const owner = accountID();
  if (!isPublic) {
    const result = await sync(true);
    if (result.failures.some(({ item }) =>
      item.id === collection.id || ("collectionId" in item && item.collectionId === collection.id),
    )) throw new Error("请先处理这个卡片库的待同步修改，再导出。");
  }
  if (owner !== accountID()) throw new Error("账号已切换，请重新导出");
  const prefix = isPublic ? "/admin/public/collections/" : "/collections/";
  const file = await apiFile(prefix + encodeURIComponent(collection.id) + "/export?format=" + format);
  if (owner !== accountID()) throw new Error("账号已切换，请重新导出");
  const url = URL.createObjectURL(file);
  const link = document.createElement("a");
  link.href = url;
  link.download = (collection.name.replace(/[\\/:*?"<>|]/g, "_").slice(0, 80) || "卡片库") + "." + format;
  document.body.append(link);
  link.click();
  link.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}
