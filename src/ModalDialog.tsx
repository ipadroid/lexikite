import { useEffect, useId, useRef, type ReactNode } from "react";
import { X } from "lucide-react";

/**
 * 通用模态弹窗组件：基于原生 dialog 提供遮罩、Esc 关闭与焦点管理。
 */
export function ModalDialog({
  open,
  title,
  busy = false,
  wide = false,
  onClose,
  children,
}: {
  open: boolean;
  title: string;
  busy?: boolean;
  wide?: boolean;
  onClose: () => void;
  children: ReactNode;
}) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const titleID = useId();

  useEffect(() => {
    const element = dialogRef.current;
    if (!open || !element) return;
    if (!element.open) element.showModal();
    return () => {
      if (element.open) element.close();
    };
  }, [open]);

  if (!open) return null;

  return (
    <dialog
      ref={dialogRef}
      className={`app-modal-dialog${wide ? " is-wide" : ""}`}
      aria-modal="true"
      aria-labelledby={titleID}
      onCancel={(event) => {
        event.preventDefault();
        if (!busy) onClose();
      }}
      onClick={(event) => {
        if (busy || event.target !== event.currentTarget) return;
        const bounds = event.currentTarget.getBoundingClientRect();
        if (
          event.clientX < bounds.left ||
          event.clientX > bounds.right ||
          event.clientY < bounds.top ||
          event.clientY > bounds.bottom
        ) {
          onClose();
        }
      }}
    >
      <header className="import-dialog-header">
        <h2 id={titleID}>{title}</h2>
        <button
          type="button"
          className="import-dialog-close"
          aria-label={`关闭${title}`}
          title="关闭"
          disabled={busy}
          onClick={onClose}
        >
          <X size={20} aria-hidden="true" />
        </button>
      </header>
      <div className="app-modal-body">{children}</div>
    </dialog>
  );
}
