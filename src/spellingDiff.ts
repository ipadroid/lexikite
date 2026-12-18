export type DiffCell = {
  kind: "equal" | "missing" | "extra" | "replace";
  expected?: string;
  actual?: string;
};

/**
 * 短词拼写编辑距离（上限 60 字符，超出返回空数组不计算）。
 * 归一化：trim、转小写、弯引号转直引号；输出单元格可重建归一化后的参考与作答。
 */
export function spellingDiff(reference: string, answer: string): DiffCell[] {
  const normalize = (s: string) => Array.from(s.trim().toLowerCase().replace(/[’‘]/g, "'"));
  const a = normalize(reference);
  const b = normalize(answer);
  if (a.length > 60 || b.length > 60) return [];
  const dp: number[][] = Array.from({ length: a.length + 1 }, () => new Array<number>(b.length + 1).fill(0));
  for (let i = 0; i <= a.length; i++) dp[i][0] = i;
  for (let j = 0; j <= b.length; j++) dp[0][j] = j;
  for (let i = 1; i <= a.length; i++) {
    for (let j = 1; j <= b.length; j++) {
      dp[i][j] = Math.min(dp[i - 1][j] + 1, dp[i][j - 1] + 1, dp[i - 1][j - 1] + (a[i - 1] === b[j - 1] ? 0 : 1));
    }
  }
  let i = a.length;
  let j = b.length;
  const out: DiffCell[] = [];
  while (i > 0 || j > 0) {
    if (i > 0 && j > 0 && a[i - 1] === b[j - 1] && dp[i][j] === dp[i - 1][j - 1]) {
      out.push({ kind: "equal", expected: a[--i], actual: b[--j] });
    } else if (i > 0 && dp[i][j] === dp[i - 1][j] + 1) {
      out.push({ kind: "missing", expected: a[--i] });
    } else if (j > 0 && dp[i][j] === dp[i][j - 1] + 1) {
      out.push({ kind: "extra", actual: b[--j] });
    } else if (i > 0 && j > 0) {
      const expected = a[--i];
      const actual = b[--j];
      out.push({ kind: "replace", expected, actual });
    } else {
      throw new Error("invalid diff state");
    }
  }
  return out.reverse();
}
