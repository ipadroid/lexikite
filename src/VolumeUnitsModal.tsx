import { useEffect, useState } from "react";
import { ArrowDown, ArrowUp, X } from "lucide-react";
import { ModalDialog } from "./ModalDialog";
import type { Collection } from "./types";

/**
 * 前后台共用的“管理单元”弹窗组件：支持添加未归册卡片库、修改单元编号、调整顺序与移出。
 * drawer=true 时改为右侧抽屉并以列表方式添加卡片库（教材管理页一站式编排）；
 * 缺省保持原居中弹窗与下拉添加（管理端保持原行为）。两者共用同一份本地编辑→一次保存语义。
 */
export function VolumeUnitsModal({
  open,
  sectionName,
  initialUnits,
  choices,
  busy,
  showPublishStatus = false,
  drawer = false,
  onClose,
  onPublishUnit,
  onSave,
}: {
  open: boolean;
  sectionName: string;
  initialUnits: Collection[];
  choices: Collection[];
  busy: boolean;
  showPublishStatus?: boolean;
  drawer?: boolean;
  onClose: () => void;
  onPublishUnit?: (unit: Collection) => Promise<void>;
  onSave: (units: Collection[]) => void;
}) {
  const [units, setUnits] = useState<Collection[]>(initialUnits);

  useEffect(() => {
    if (open) setUnits(initialUnits);
  }, [open, initialUnits]);

  const available = [
    ...choices,
    ...initialUnits.filter((item) => !item.archived && !item.deleted),
  ].filter(
    (item, index, arr) =>
      arr.findIndex((candidate) => candidate.id === item.id) === index &&
      !units.some((unit) => unit.id === item.id),
  );

  const title = sectionName ? `管理单元 · ${sectionName}` : "管理单元";

  // 抽屉形态的 Esc 关闭（与 ModalDialog 原生 dialog 的 Cancel 口径一致：busy 时不关闭）。
  useEffect(() => {
    if (!open || !drawer) return;
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape" && !busy) onClose();
    };
    document.addEventListener("keydown", onKeyDown);
    return () => document.removeEventListener("keydown", onKeyDown);
  }, [open, drawer, busy, onClose]);

  const move = (index: number, offset: number) => {
    const reordered = [...units];
    const target = index + offset;
    if (target < 0 || target >= reordered.length) return;
    [reordered[index], reordered[target]] = [reordered[target], reordered[index]];
    setUnits(reordered);
  };

  const form = open ? (
        <form
          className="inline-editor-form"
          onSubmit={(event) => {
            event.preventDefault();
            onSave(units);
          }}
        >
          <fieldset className="textbook-fieldset" disabled={busy}>
            {!drawer && (
              <div className="textbook-actions">
                <label>
                  选择未归册的卡片库（选中后自动加入下方列表）
                  <select
                    value=""
                    onChange={(event) => {
                      const item = available.find(
                        (candidate) => candidate.id === event.target.value,
                      );
                      if (item) setUnits((current) => [...current, item]);
                    }}
                  >
                    <option value="">
                      {available.length ? "请选择卡片库加入单元" : "暂无可选卡片库"}
                    </option>
                    {available.map((item) => (
                      <option key={item.id} value={item.id}>
                        {item.name}
                        {showPublishStatus && !item.published ? "（草稿）" : ""}
                      </option>
                    ))}
                  </select>
                </label>
              </div>
            )}
            {drawer && <h4 className="volume-units-assigned-title">已归入单元（{units.length}）</h4>}
            <ol className="textbook-list">
              {units.map((unit, index) => (
                <li key={unit.id} className="textbook-unit-editor">
                  <div className="textbook-unit-title">
                    <strong>
                      {index + 1}. {unit.name}
                    </strong>
                    {showPublishStatus &&
                      (unit.archived ? (
                        "（已归档）"
                      ) : unit.published ? (
                        <span className="badge status-badge is-completed">已发布</span>
                      ) : (
                        <span className="badge">草稿</span>
                      ))}
                  </div>
                  <div className="textbook-unit-controls">
                    <label className="textbook-unit-code">
                      <span>单元编号</span>
                      <input
                        maxLength={40}
                        placeholder="如 U1（可选）"
                        value={unit.unitCode ?? ""}
                        onChange={(event) => {
                          const unitCode = event.target.value;
                          setUnits((items) =>
                            items.map((item) =>
                              item.id === unit.id ? { ...item, unitCode } : item,
                            ),
                          );
                        }}
                      />
                    </label>
                    <div className="textbook-actions">
                      {showPublishStatus &&
                        onPublishUnit &&
                        !unit.published &&
                        !unit.archived && (
                          <button
                            type="button"
                            onClick={() => {
                              void onPublishUnit(unit)
                                .then(() => {
                                  setUnits((items) =>
                                    items.map((item) =>
                                      item.id === unit.id
                                        ? { ...item, published: true }
                                        : item,
                                    ),
                                  );
                                })
                                .catch(() => {});
                            }}
                          >
                            发布卡片库
                          </button>
                        )}
                      <button
                        type="button"
                        disabled={index === 0}
                        aria-label={`上移 ${unit.name}`}
                        onClick={() => move(index, -1)}
                      >
                        <ArrowUp size={16} />
                      </button>
                      <button
                        type="button"
                        disabled={index === units.length - 1}
                        aria-label={`下移 ${unit.name}`}
                        onClick={() => move(index, 1)}
                      >
                        <ArrowDown size={16} />
                      </button>
                      <button
                        type="button"
                        className={drawer ? "volume-units-remove-btn" : undefined}
                        aria-label={`移出 ${unit.name}`}
                        title={drawer ? `移出 ${unit.name}` : undefined}
                        onClick={() =>
                          setUnits((items) => items.filter((item) => item.id !== unit.id))
                        }
                      >
                        {drawer ? <X size={15} aria-hidden="true" /> : "移出"}
                      </button>
                    </div>
                  </div>
                </li>
              ))}
            </ol>
            {drawer && (
              <div className="volume-units-add-list">
                <h4>添加卡片库（{available.length}）</h4>
                {available.map((item) => (
                  <div className="volume-units-add-row" key={item.id}>
                    <span>
                      {item.name}
                      {showPublishStatus && !item.published ? "（草稿）" : ""}
                    </span>
                    <button
                      type="button"
                      className="volume-units-add-btn"
                      aria-label={`归入 ${item.name}`}
                      onClick={() => setUnits((current) => [...current, item])}
                    >
                      + 归入
                    </button>
                  </div>
                ))}
                {!available.length && <p className="muted">暂无可添加的卡片库。</p>}
              </div>
            )}
            <div className="textbook-actions">
              <button type="submit" className="primary">
                保存单元
              </button>
              <button type="button" onClick={onClose}>
                取消
              </button>
            </div>
          </fieldset>
        </form>
  ) : null;

  if (drawer) {
    if (!open) return null;
    return (
      <div
        className="volume-units-drawer-backdrop"
        onClick={(event) => {
          if (!busy && event.target === event.currentTarget) onClose();
        }}
      >
        <aside className="volume-units-drawer" role="dialog" aria-modal="true" aria-label={title}>
          <header className="volume-units-drawer-header">
            <div>
              <h2>{title}</h2>
              <p>一站式完成添加卡片库、调序与单元编号</p>
            </div>
            <button
              type="button"
              className="volume-units-drawer-close"
              aria-label="关闭管理单元"
              title="关闭"
              disabled={busy}
              onClick={onClose}
            >
              <X size={20} aria-hidden="true" />
            </button>
          </header>
          <div className="volume-units-drawer-body">{form}</div>
        </aside>
      </div>
    );
  }

  return (
    <ModalDialog
      open={open}
      title={title}
      busy={busy}
      wide
      onClose={onClose}
    >
      {form}
    </ModalDialog>
  );
}
