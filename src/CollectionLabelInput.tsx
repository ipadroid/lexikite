import { X } from "lucide-react";
import {
  MAX_COLLECTION_LABEL_LENGTH,
  MAX_COLLECTION_LABELS,
  parseLabelDraftInput,
  validateCollectionLabels,
} from "./collectionLabels";

/**
 * 个人卡片库多标签输入器：
 * - 支持输入创建新标签（回车/逗号快速添加）、点击建议复用已有标签、逐个移除；
 * - 统一执行归一化、大小写不敏感去重和数量/长度上限校验。
 */
export function CollectionLabelInput({
  labels,
  onChange,
  suggestions,
  draft,
  onDraftChange,
  error,
  onErrorChange,
  disabled = false,
  labelText = "标签（选填）",
  placeholder = "输入标签后按回车添加，例如：三年级、绘本",
}: {
  labels: string[];
  onChange: (next: string[]) => void;
  suggestions: string[];
  draft: string;
  onDraftChange: (value: string) => void;
  error?: string;
  onErrorChange?: (message: string) => void;
  disabled?: boolean;
  labelText?: string;
  placeholder?: string;
}) {
  const selectedKeys = new Set(labels.map(item => item.toLowerCase()));
  const availableSuggestions = suggestions.filter(item => !selectedKeys.has(item.toLowerCase()));
  const atLimit = labels.length >= MAX_COLLECTION_LABELS;

  const appendLabels = (items: string[]) => {
    if (!items.length) return true;
    const validated = validateCollectionLabels([...labels, ...items]);
    if (validated.error) {
      onErrorChange?.(validated.error);
      return false;
    }
    onErrorChange?.("");
    onChange(validated.labels);
    return true;
  };

  const commitDraft = () => {
    const parsed = parseLabelDraftInput(draft);
    if (!parsed.length) {
      if (draft) onDraftChange("");
      return;
    }
    if (appendLabels(parsed)) {
      onDraftChange("");
    }
  };

  const removeLabel = (target: string) => {
    const key = target.toLowerCase();
    onChange(labels.filter(item => item.toLowerCase() !== key));
    onErrorChange?.("");
  };

  return (
    <div className="collection-label-editor">
      <div className="collection-label-editor-head">
        <span>{labelText}</span>
        <small>
          {labels.length}/{MAX_COLLECTION_LABELS} · 每个不超过 {MAX_COLLECTION_LABEL_LENGTH} 字
        </small>
      </div>
      {labels.length > 0 && (
        <div className="collection-label-selected" role="list" aria-label="已添加的标签">
          {labels.map(item => (
            <span key={item.toLowerCase()} className="collection-label-pill" role="listitem">
              <span>{item}</span>
              <button
                type="button"
                className="collection-label-pill-remove"
                aria-label={`移除标签：${item}`}
                disabled={disabled}
                onClick={() => removeLabel(item)}
              >
                <X size={12} aria-hidden="true" />
              </button>
            </span>
          ))}
        </div>
      )}
      <div className="collection-label-input-row">
        <input
          type="text"
          value={draft}
          disabled={disabled}
          maxLength={MAX_COLLECTION_LABEL_LENGTH * 2}
          placeholder={placeholder}
          aria-label="添加卡片库标签"
          onChange={event => {
            onDraftChange(event.target.value);
            if (error) onErrorChange?.("");
          }}
          onKeyDown={event => {
            if (event.nativeEvent.isComposing) return;
            if (event.key === "Enter" || event.key === "," || event.key === "，") {
              event.preventDefault();
              commitDraft();
            }
          }}
        />
        <button
          type="button"
          disabled={disabled || (!draft.trim() && atLimit)}
          onClick={commitDraft}
        >
          添加标签
        </button>
      </div>
      {error && (
        <p className="collection-label-error" role="alert">
          {error}
        </p>
      )}
      {availableSuggestions.length > 0 && (
        <div className="collection-label-suggestions">
          <small>已有标签：</small>
          <div className="collection-label-suggestion-list">
            {availableSuggestions.map(item => (
              <button
                key={item.toLowerCase()}
                type="button"
                className="collection-label-suggestion"
                disabled={disabled || atLimit}
                onClick={() => appendLabels([item])}
              >
                ＋ {item}
              </button>
            ))}
          </div>
        </div>
      )}
    </div>
  );
}
