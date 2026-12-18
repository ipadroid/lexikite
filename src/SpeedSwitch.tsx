import { Gauge } from "lucide-react";
import type { Speed } from "./types";
import "./speed-switch.css";

// 语速开关是一个整体单按钮（role=switch）：只显示当前语速态，点击任意位置来回切换。
// 配色全部走 theme.css 主题变量（--wc-surface/--wc-accent/--wc-text-* 等），
// 五套主题（含深色）同源着色，不写死设计图示例色。与 StudyDeck 翻译开关独立类名。
export function SpeedSwitch({ speed, onChange }: { speed: Speed; onChange: (speed: Speed) => void }) {
  const slow = speed === "slow";
  return <button type="button" className="speed-segmented" role="switch" aria-checked={slow}
    aria-label={slow ? "慢速 0.7x，点击切换为正常语速" : "正常语速，点击切换为慢速 0.7x"}
    title={slow ? "慢速 0.7x（播放调速），点击切换为正常语速" : "正常语速，点击切换为慢速 0.7x"}
    onClick={() => onChange(slow ? "normal" : "slow")}
    onKeyDown={event => {
      if (event.key === "ArrowLeft" || event.key === "ArrowRight") {
        event.preventDefault();
        onChange(event.key === "ArrowRight" ? "slow" : "normal");
      }
    }}>
    <Gauge size={15} aria-hidden="true" />{slow ? "慢速 0.7x" : "正常语速"}
  </button>;
}
