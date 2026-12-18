import { useEffect, useId, useRef, useState, type KeyboardEvent } from "react";
import { Check, ChevronDown } from "lucide-react";
import { THEMES, useTheme, type ThemeDefinition } from "./theme";

function ThemeSwatches({ swatches }: Pick<ThemeDefinition, "swatches">) {
  return (
    <span className="theme-option-preview" aria-hidden="true">
      {swatches.map((color) => <i key={color} style={{ background: color }} />)}
    </span>
  );
}

type ThemePickerProps = {
  /** grid 用于登录页，stacked 用于设置页。 */
  variant?: "grid" | "stacked";
  /** 是否显示主题说明文字。 */
  showDescription?: boolean;
  /** 无障碍标签，默认「界面主题」。 */
  label?: string;
};

/**
 * 主题选择器：提供五套主题的名称、配色预览与选中标记。
 * 使用原生单选按钮，键盘方向键即可在主题之间切换。
 */
export function ThemePicker({
  variant = "grid",
  showDescription = false,
  label = "界面主题",
}: ThemePickerProps) {
  const [theme, setTheme] = useTheme();
  const groupName = useId();

  return (
    <fieldset
      className={`theme-picker${variant === "stacked" ? " is-stacked" : ""}`}
    >
      <legend className="theme-picker-legend">{label}</legend>
      <div className="theme-picker-options">
        {THEMES.map((option) => {
          const selected = theme === option.id;
          return (
            <label
              key={option.id}
              className={`theme-option${selected ? " is-selected" : ""}`}
            >
              <input
                type="radio"
                name={groupName}
                value={option.id}
                checked={selected}
                onChange={() => setTheme(option.id)}
              />
              <ThemeSwatches swatches={option.swatches} />
              <span className="theme-option-text">
                <span className="theme-option-name">{option.name}</span>
                {showDescription && (
                  <span className="theme-option-description">{option.description}</span>
                )}
              </span>
              {selected && (
                <span className="theme-option-check" aria-hidden="true">
                  ✓
                </span>
              )}
            </label>
          );
        })}
      </div>
    </fieldset>
  );
}

export function ThemeMenu() {
  const [theme, setTheme] = useTheme();
  const selected = THEMES.findIndex((option) => option.id === theme);
  const current = THEMES[selected];
  const [active, setActive] = useState(-1);
  const open = active >= 0;
  const root = useRef<HTMLDivElement>(null);
  const trigger = useRef<HTMLButtonElement>(null);
  const items = useRef<Array<HTMLButtonElement | null>>([]);
  const id = useId();

  useEffect(() => {
    if (!open) return;
    const closeOutside = (event: PointerEvent) => {
      if (!root.current?.contains(event.target as Node)) setActive(-1);
    };
    document.addEventListener("pointerdown", closeOutside);
    return () => document.removeEventListener("pointerdown", closeOutside);
  }, [open]);

  useEffect(() => {
    if (active >= 0) items.current[active]?.focus();
  }, [active]);

  function handleMenuKey(event: KeyboardEvent<HTMLDivElement>) {
    switch (event.key) {
      case "Escape":
        event.preventDefault();
        setActive(-1);
        trigger.current?.focus();
        break;
      case "Tab":
        // 让浏览器从触发按钮继续移动焦点。
        trigger.current?.focus();
        setActive(-1);
        break;
      case "ArrowDown":
      case "ArrowUp": {
        event.preventDefault();
        const step = event.key === "ArrowDown" ? 1 : -1;
        setActive((index) => (index + step + THEMES.length) % THEMES.length);
        break;
      }
      case "Home":
      case "End":
        event.preventDefault();
        setActive(event.key === "Home" ? 0 : THEMES.length - 1);
        break;
    }
  }

  return (
    <div className="theme-menu" ref={root} onBlur={(event) => {
      if (!event.currentTarget.contains(event.relatedTarget)) setActive(-1);
    }}>
      <button
        ref={trigger}
        type="button"
        className="theme-menu-trigger"
        aria-label={`界面主题：${current.name}`}
        aria-haspopup="menu"
        aria-expanded={open}
        aria-controls={open ? id : undefined}
        onClick={() => setActive(open ? -1 : selected)}
        onKeyDown={(event) => {
          if (event.key === "ArrowDown" || event.key === "ArrowUp") {
            event.preventDefault();
            setActive(event.key === "ArrowDown" ? 0 : THEMES.length - 1);
          }
        }}
      >
        <ThemeSwatches swatches={current.swatches} />
        <span className="theme-menu-name">{current.name}</span>
        <ChevronDown size={14} aria-hidden="true" />
      </button>
      {open && (
        <div className="theme-menu-options" role="menu" aria-label="界面主题" id={id} onKeyDown={handleMenuKey}>
          {THEMES.map((option, index) => (
            <button
              key={option.id}
              ref={(node) => { items.current[index] = node; }}
              type="button"
              className="theme-menu-option"
              role="menuitemradio"
              aria-checked={index === selected}
              aria-label={option.name}
              aria-describedby={`${id}-description-${index}`}
              tabIndex={-1}
              onClick={() => {
                setTheme(option.id);
                setActive(-1);
                trigger.current?.focus();
              }}
            >
              <ThemeSwatches swatches={option.swatches} />
              <span>
                <strong>{option.name}</strong>
                <small id={`${id}-description-${index}`}>{option.description}</small>
              </span>
              {index === selected && <Check size={16} aria-hidden="true" />}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}
