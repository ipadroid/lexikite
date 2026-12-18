import { useEffect, useRef, useState } from "react";
import { Lock, Plus, ShieldCheck, UserCheck, Users } from "lucide-react";
import { api, post } from "./db";
import type { Learner, LearnerRole, SessionMode } from "./types";

const PRESET_COLORS = [
  "#4f46e5",
  "#0ea5e9",
  "#10b981",
  "#f59e0b",
  "#ec4899",
  "#8b5cf6",
  "#ef4444",
  "#14b8a6",
];

/** 顶栏学习档案与模式切换器 */
export function LearnerSwitcher({
  learners,
  activeLearnerId,
  sessionMode,
  busy,
  onSwitch,
  onRequestUnlock,
}: {
  learners: Learner[];
  activeLearnerId: string;
  sessionMode: SessionMode;
  busy: boolean;
  onSwitch: (learnerId: string, mode?: SessionMode) => Promise<void>;
  onRequestUnlock: () => void;
}) {
  const activeLearners = learners.filter((item) => !item.archived);
  const current =
    activeLearners.find((item) => item.id === activeLearnerId) ??
    learners.find((item) => item.id === activeLearnerId);

  if (sessionMode === "student") {
    return (
      <div className="learner-switcher is-student" aria-label="学生模式状态">
        <span
          className="learner-dot"
          style={{ background: current?.avatarOrColor || "#4f46e5" }}
          aria-hidden="true"
        />
        <span className="learner-current-name">
          <span className="learner-name" title={current?.name}>{current?.name || "学生"}</span>
          <span>· 学生模式</span>
        </span>
        <button
          type="button"
          className="unlock-button"
          disabled={busy}
          onClick={onRequestUnlock}
        >
          <Lock size={14} aria-hidden="true" />
          <span>家长解锁</span>
        </button>
      </div>
    );
  }

  return (
    <div className="learner-switcher is-parent" aria-label="家长模式学习档案切换">
      <span
        className="learner-dot"
        style={{ background: current?.avatarOrColor || "#4f46e5" }}
        aria-hidden="true"
      />
      <select
        aria-label="切换当前学习档案"
        value={activeLearnerId}
        disabled={busy || activeLearners.length === 0}
        onChange={(e) => void onSwitch(e.target.value, "parent")}
      >
        {activeLearners.map((item) => (
          <option key={item.id} value={item.id}>
            {item.name}（{item.roleType === "child" ? "孩子" : "本人"}）
          </option>
        ))}
      </select>
      <button
        type="button"
        className="student-enter-button"
        disabled={busy || !activeLearnerId}
        title="切换到学生模式，仅保留任务、学习、练习与进度"
        onClick={() => void onSwitch(activeLearnerId, "student")}
      >
        <UserCheck size={14} aria-hidden="true" />
        <span>进入学生模式</span>
      </button>
    </div>
  );
}

/** 学生模式切回家长模式的密码解锁弹窗 */
export function UnlockModal({
  open,
  busy,
  error,
  onClose,
  onSubmit,
}: {
  open: boolean;
  busy: boolean;
  error: string;
  onClose: () => void;
  onSubmit: (password: string) => Promise<void>;
}) {
  const [password, setPassword] = useState("");
  const dialog = useRef<HTMLDialogElement>(null);
  useEffect(() => {
    const element = dialog.current;
    if (!element) return;
    if (!open) {
      if (element.open) element.close();
      return;
    }
    if (!element.open) element.showModal();
  }, [open]);
  const dismiss = () => {
    if (busy) return;
    setPassword("");
    onClose();
  };
  return (
    <dialog
      ref={dialog}
      className="unlock-dialog"
      aria-labelledby="unlock-modal-title"
      onCancel={(e) => {
        e.preventDefault();
        dismiss();
      }}
      onClick={(e) => {
        if (e.target !== e.currentTarget) return;
        const bounds = e.currentTarget.getBoundingClientRect();
        if (e.clientX < bounds.left || e.clientX > bounds.right || e.clientY < bounds.top || e.clientY > bounds.bottom) dismiss();
      }}
    >
      <form
        onSubmit={async (e) => {
          e.preventDefault();
          if (!password || busy) return;
          await onSubmit(password);
          setPassword("");
        }}
      >
        <div className="section-head">
          <h3 id="unlock-modal-title">
            <ShieldCheck size={18} aria-hidden="true" /> 家长解锁
          </h3>
        </div>
        <p className="muted">请输入家庭账号登录密码，解锁后返回家长管理模式。</p>
        <label className="field-stack">
          <span>账号密码</span>
          <input
            type="password"
            autoComplete="current-password"
            placeholder="请输入登录密码"
            value={password}
            disabled={busy}
            onChange={(e) => setPassword(e.target.value)}
          />
        </label>
        {error && (
          <p className="notice" role="alert">
            {error}
          </p>
        )}
        <div className="actions">
          <button type="submit" className="primary" disabled={busy || !password}>
            {busy ? "正在验证…" : "确认解锁"}
          </button>
          <button
            type="button"
            disabled={busy}
            onClick={dismiss}
          >
            取消
          </button>
        </div>
      </form>
    </dialog>
  );
}

/** 家长设置中的家庭学习档案管理面板 */
export function LearnerManager({
  learners,
  activeLearnerId,
  onChanged,
  onSwitch,
  onError,
}: {
  learners: Learner[];
  activeLearnerId: string;
  onChanged: () => Promise<void>;
  onSwitch: (learnerId: string, mode?: SessionMode) => Promise<void>;
  onError: (message: string) => void;
}) {
  const [name, setName] = useState("");
  const [roleType, setRoleType] = useState<LearnerRole>("child");
  const [color, setColor] = useState(PRESET_COLORS[1]);
  const [busy, setBusy] = useState(false);
  const [editingId, setEditingId] = useState("");
  const [editName, setEditName] = useState("");
  const [editRole, setEditRole] = useState<LearnerRole>("child");
  const [editColor, setEditColor] = useState(PRESET_COLORS[0]);

  const createLearner = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!name.trim() || busy) return;
    setBusy(true);
    try {
      await post<Learner>("/learners", {
        name: name.trim(),
        roleType,
        avatarOrColor: color,
      });
      setName("");
      await onChanged();
    } catch (err) {
      onError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const saveEdit = async (id: string) => {
    if (!editName.trim() || busy) return;
    setBusy(true);
    try {
      await api<Learner>("/learners/" + encodeURIComponent(id), {
        method: "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          name: editName.trim(),
          roleType: editRole,
          avatarOrColor: editColor,
        }),
      });
      setEditingId("");
      await onChanged();
    } catch (err) {
      onError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  const toggleArchive = async (learner: Learner) => {
    if (busy) return;
    setBusy(true);
    try {
      await post<Learner>(
        "/learners/" + encodeURIComponent(learner.id) + "/archive",
        { archived: !learner.archived },
      );
      await onChanged();
    } catch (err) {
      onError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  };

  return (
    <section className="learner-manager" aria-label="家庭学习档案管理">
      <h3>
        <Users size={18} aria-hidden="true" /> 家庭学习档案
      </h3>
      <p className="muted">
        每个学习档案拥有独立的作答记录、巩固进度与家庭任务，共享家庭词库和音频资源。
      </p>

      <div className="learner-list">
        {learners.map((item) => {
          const isEditing = editingId === item.id;
          const isActive = activeLearnerId === item.id;
          return (
            <div
              key={item.id}
              className={`learner-row${isActive ? " is-active" : ""}${item.archived ? " is-archived" : ""}`}
            >
              {isEditing ? (
                <div className="learner-edit-form">
                  <input
                    aria-label="档案名称"
                    value={editName}
                    maxLength={40}
                    onChange={(e) => setEditName(e.target.value)}
                  />
                  <select
                    aria-label="档案类型"
                    value={editRole}
                    onChange={(e) => setEditRole(e.target.value as LearnerRole)}
                  >
                    <option value="child">孩子</option>
                    <option value="self">本人</option>
                  </select>
                  <div className="color-swatches" role="radiogroup" aria-label="标识颜色">
                    {PRESET_COLORS.map((c) => (
                      <button
                        key={c}
                        type="button"
                        className={`color-swatch${editColor === c ? " is-selected" : ""}`}
                        style={{ background: c }}
                        aria-label={`颜色 ${c}`}
                        onClick={() => setEditColor(c)}
                      />
                    ))}
                  </div>
                  <div className="actions">
                    <button
                      type="button"
                      className="primary"
                      disabled={busy || !editName.trim()}
                      onClick={() => void saveEdit(item.id)}
                    >
                      保存
                    </button>
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => setEditingId("")}
                    >
                      取消
                    </button>
                  </div>
                </div>
              ) : (
                <>
                  <div className="learner-info">
                    <span
                      className="learner-dot"
                      style={{ background: item.avatarOrColor || "#4f46e5" }}
                      aria-hidden="true"
                    />
                    <div>
                      <strong>{item.name}</strong>
                      <small className="muted">
                        {item.roleType === "child" ? "孩子" : "本人"}
                        {isActive ? " · 当前激活" : ""}
                        {item.archived ? " · 已归档" : ""}
                      </small>
                    </div>
                  </div>
                  <div className="actions">
                    {!item.archived && (
                      <>
                        {!isActive && (
                          <button
                            type="button"
                            disabled={busy}
                            onClick={() => void onSwitch(item.id, "parent")}
                          >
                            设为当前
                          </button>
                        )}
                        <button
                          type="button"
                          disabled={busy}
                          onClick={() => void onSwitch(item.id, "student")}
                        >
                          进入学生模式
                        </button>
                      </>
                    )}
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => {
                        setEditingId(item.id);
                        setEditName(item.name);
                        setEditRole(item.roleType);
                        setEditColor(item.avatarOrColor || PRESET_COLORS[0]);
                      }}
                    >
                      编辑
                    </button>
                    <button
                      type="button"
                      disabled={busy}
                      onClick={() => void toggleArchive(item)}
                    >
                      {item.archived ? "恢复" : "归档"}
                    </button>
                  </div>
                </>
              )}
            </div>
          );
        })}
      </div>

      <form className="learner-create-form" onSubmit={createLearner}>
        <input
          aria-label="新学习档案名称"
          placeholder="新增学习档案名称（如：小明）"
          value={name}
          maxLength={40}
          disabled={busy}
          onChange={(e) => setName(e.target.value)}
        />
        <select
          aria-label="新学习档案类型"
          value={roleType}
          disabled={busy}
          onChange={(e) => setRoleType(e.target.value as LearnerRole)}
        >
          <option value="child">孩子</option>
          <option value="self">本人</option>
        </select>
        <div className="color-swatches" role="radiogroup" aria-label="选择标识颜色">
          {PRESET_COLORS.map((c) => (
            <button
              key={c}
              type="button"
              className={`color-swatch${color === c ? " is-selected" : ""}`}
              style={{ background: c }}
              aria-label={`颜色 ${c}`}
              onClick={() => setColor(c)}
            />
          ))}
        </div>
        <button type="submit" className="primary" disabled={busy || !name.trim()}>
          <Plus size={15} aria-hidden="true" /> 添加档案
        </button>
      </form>
    </section>
  );
}
