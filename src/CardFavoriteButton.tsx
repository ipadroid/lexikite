import { Star } from "lucide-react";
import "./card-favorites.css";

/**
 * 共用卡片收藏星形按钮：未收藏空心弱色、已收藏实心（色走主题变量）；
 * 独立可达（aria-pressed + 中文 aria-label），点击阻止冒泡，不触发卡面其他动作。
 */
export function CardFavoriteButton({
  cardId,
  word,
  favorited,
  onToggle,
  className = "",
}: {
  cardId: string;
  /** 卡片英文词面（有则写入 aria-label 区分是哪张卡；题卡服务端题目无可靠词面时可省略）。 */
  word?: string;
  favorited: boolean;
  onToggle: (cardId: string) => void;
  className?: string;
}) {
  const label = favorited
    ? word
      ? `取消收藏：${word}`
      : "取消收藏这张卡"
    : word
      ? `收藏这张卡：${word}`
      : "收藏这张卡";
  return (
    <button
      type="button"
      className={`card-favorite-btn${favorited ? " is-favorited" : ""}${className ? ` ${className}` : ""}`}
      aria-pressed={favorited}
      aria-label={label}
      title={label}
      onClick={(event) => {
        event.stopPropagation();
        onToggle(cardId);
      }}
    >
      <Star size={18} strokeWidth={2} fill={favorited ? "currentColor" : "none"} aria-hidden="true" />
    </button>
  );
}
