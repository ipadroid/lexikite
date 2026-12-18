import { spellingDiff } from "./spellingDiff";

/**
 * 拼写差异展示：禁止只靠颜色——漏写用下划线、多写用删除线、替换两者并用，
 * 并附读屏文本（sr-only）。单元格文本与 title 说明与颜色无关即可读。
 */
export function SpellingDiff({ reference, answer }: { reference: string; answer: string }) {
  const cells = spellingDiff(reference, answer);
  if (!cells.length) return null;
  return (
    <span className="spelling-diff" aria-label="拼写差异">
      {cells.map((cell, index) => {
        if (cell.kind === "missing") {
          return (
            <span key={index} className="diff-missing" title={`漏写 ${cell.expected}`}>
              <span className="sr-only">漏写</span>
              <u>{cell.expected}</u>
            </span>
          );
        }
        if (cell.kind === "extra") {
          return (
            <span key={index} className="diff-extra" title={`多写 ${cell.actual}`}>
              <span className="sr-only">多写</span>
              <s>{cell.actual}</s>
            </span>
          );
        }
        if (cell.kind === "replace") {
          return (
            <span key={index} className="diff-replace" title={`应为 ${cell.expected}`}>
              <span className="sr-only">由 {cell.actual} 改为 {cell.expected}</span>
              <s>{cell.actual}</s>
              <u>{cell.expected}</u>
            </span>
          );
        }
        return (
          <span key={index}>
            {cell.actual}
          </span>
        );
      })}
    </span>
  );
}
