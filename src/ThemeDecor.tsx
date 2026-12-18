import { useTheme } from "./theme";

/**
 * 主题装饰：全部为项目自绘的原创图形，仅用于导航品牌区与学习卡片边角，
 * 不进入正文与操作区，避免遮挡文字或影响点击。
 */

/** 星空探险：斜向上升空的火箭。 */
function Rocket({ size = 26 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" aria-hidden="true" focusable="false">
      <path
        d="M12 1.8c3 2.3 4.7 5.7 4.7 9.4v3.5H7.3v-3.5c0-3.7 1.7-7.1 4.7-9.4Z"
        fill="#ffffff"
        stroke="#2f4f9e"
        strokeWidth="1.3"
        strokeLinejoin="round"
      />
      <circle cx="12" cy="8.4" r="2.2" fill="#8ec5ff" stroke="#2f4f9e" strokeWidth="1.1" />
      <path d="M7.3 11.9 4.6 15.4v3.1h2.9Z" fill="#4a6fd4" stroke="#2f4f9e" strokeWidth="1.1" strokeLinejoin="round" />
      <path d="M16.7 11.9 19.4 15.4v3.1h-2.9Z" fill="#4a6fd4" stroke="#2f4f9e" strokeWidth="1.1" strokeLinejoin="round" />
      <path d="M10.2 16.6c0 2.2.6 3.6 1.8 5.4 1.2-1.8 1.8-3.2 1.8-5.4Z" fill="#ff9a2e" />
      <path d="M11.3 17.2c0 1.4.3 2.4.7 3.4.4-1 .7-2 .7-3.4Z" fill="#ffd166" />
    </svg>
  );
}

/** 星空探险：带光环的星球。 */
function Planet({ size = 22 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" aria-hidden="true" focusable="false">
      <circle cx="12" cy="12" r="5.2" fill="#4a6fd4" />
      <path d="M9.3 9.1c1.4-1.1 3.4-1.3 5-.4" stroke="#bcd6ff" strokeWidth="1.2" strokeLinecap="round" fill="none" />
      <ellipse
        cx="12"
        cy="12.4"
        rx="10"
        ry="3.2"
        fill="none"
        stroke="#ff9a2e"
        strokeWidth="1.4"
        transform="rotate(-18 12 12.4)"
      />
      <circle cx="19.6" cy="8.6" r="1.5" fill="#ffd166" />
    </svg>
  );
}

/** 星空探险：星轨与星星。 */
function StarTrail() {
  return (
    <svg width="88" height="36" viewBox="0 0 64 26" aria-hidden="true" focusable="false">
      <path
        d="M2 22c10-16 26-21 40-15 6 2.6 10 7 12 12"
        fill="none"
        stroke="#7aa7ef"
        strokeWidth="1.6"
        strokeLinecap="round"
        strokeDasharray="3 5"
      />
      <path d="M12 4.2l1.1 2.6 2.8.3-2.1 1.8.6 2.7-2.4-1.5-2.4 1.5.6-2.7L8.1 7l2.8-.3Z" fill="#ffd166" />
      <path d="M48 3.4l.7 1.7 1.9.2-1.4 1.2.4 1.8-1.6-1-1.6 1 .4-1.8-1.4-1.2 1.9-.2Z" fill="#4a6fd4" />
    </svg>
  );
}

/** 草莓花园：带叶子的草莓。 */
function Strawberry({ size = 22 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" aria-hidden="true" focusable="false">
      <path
        d="M12 7.4c4.3 0 7.3 3.5 7.3 7.8 0 3.5-3.3 5.9-7.3 5.9s-7.3-2.4-7.3-5.9c0-4.3 3-7.8 7.3-7.8Z"
        fill="#e0436c"
      />
      <path
        d="M12 7.4c-1.6-1.7-3.7-2.1-5.2-1.3.9 1.3 1.4 2.3 1.3 3.3-1.2-.9-2.6-1-3.7-.4 1.4 1.6 3.4 2.3 5.4 2 0-.8.4-1.9 1.2-2.6-.6-.6-.8-1-.1-1Z"
        fill="#4fae63"
      />
      <path d="M12 7.4c1.6-1.7 3.7-2.1 5.2-1.3-.9 1.3-1.4 2.3-1.3 3.3 1.2-.9 2.6-1 3.7-.4-1.4 1.6-3.4 2.3-5.4 2 0-.8-.4-1.9-1.2-2.6.6-.6.8-1 .1-1Z" fill="#63c47a" />
      <circle cx="10.4" cy="11.6" r="0.85" fill="#ffe6a8" />
      <circle cx="14.2" cy="12.4" r="0.85" fill="#ffe6a8" />
      <circle cx="12" cy="15.2" r="0.85" fill="#ffe6a8" />
    </svg>
  );
}

/** 草莓花园：小花。 */
function Flower({ size = 20 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" aria-hidden="true" focusable="false">
      <g fill="#f58ab0">
        <circle cx="12" cy="6.6" r="4.1" />
        <circle cx="17.1" cy="10.4" r="4.1" />
        <circle cx="15.1" cy="16.6" r="4.1" />
        <circle cx="8.9" cy="16.6" r="4.1" />
        <circle cx="6.9" cy="10.4" r="4.1" />
      </g>
      <circle cx="12" cy="12" r="3.3" fill="#ffd166" />
      <circle cx="12" cy="12" r="1.4" fill="#f4a93c" />
    </svg>
  );
}

/** 导航品牌区装饰。 */
export function BrandDecor() {
  const [theme] = useTheme();
  if (theme === "starlight") {
    return (
      <span className="brand-decor theme-decor" aria-hidden="true">
        <Rocket size={20} />
        <Planet size={17} />
      </span>
    );
  }
  if (theme === "strawberry") {
    return (
      <span className="brand-decor theme-decor" aria-hidden="true">
        <Strawberry size={18} />
        <Flower size={16} />
      </span>
    );
  }
  return null;
}

/** 学习卡片边角装饰。 */
export function CardCornerDecor() {
  const [theme] = useTheme();
  if (theme === "starlight") {
    return (
      <span className="card-corner-decor theme-decor" aria-hidden="true">
        <StarTrail />
      </span>
    );
  }
  if (theme === "strawberry") {
    return (
      <span className="card-corner-decor theme-decor" aria-hidden="true">
        <Flower size={31} />
      </span>
    );
  }
  return null;
}
