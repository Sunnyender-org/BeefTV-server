import React, { useEffect, useState } from "react";
import {
  Link,
  useNavigate,
  useParams,
  useSearchParams,
} from "react-router-dom";
import {
  metadataFromForm,
  publishingInstruction,
  statusLabel,
} from "./api.mjs";
import { prepareUpload } from "./archive.mjs";
import { splitRequirements } from "./review.mjs";
import {
  CopyButton,
  Feedback,
  FileList,
  IdentityError,
  LoginGate,
  Requirements,
  Showcase,
} from "./common";

const emptyForm = {
  name: "",
  description: "",
  versionLabel: "1.0.0",
  license: "",
  sourceUrl: "",
  minClientVersion: "",
  requirements: [],
  requirementNotes: "",
  showcase: "",
};
function toForm(meta) {
  return {
    ...emptyForm,
    ...meta,
    ...splitRequirements(meta),
    showcase: (meta.showcase || []).map((item) => item.url).join("\n"),
    showcaseOriginal: meta.showcase || [],
  };
}

export function MySubmissions({ api, identity, notifications, refreshNotifications }) {
  const [state, setState] = useState({ loading: true }),
    [reload, setReload] = useState(0),
    [reading, setReading] = useState(null),
    [notificationError, setNotificationError] = useState(null);
  useEffect(() => {
    if (!identity.user) return;
    const abort = new AbortController();
    setState({ loading: true });
    api("/submissions", { signal: abort.signal })
      .then((data) => setState({ data }))
      .catch((error) => {
        if (error.name !== "AbortError") setState({ error });
      });
    return () => abort.abort();
  }, [api, identity.user, reload]);
  if (identity.loading) return <Feedback loading />;
  if (identity.error && identity.error.status !== 401)
    return <IdentityError identity={identity} />;
  if (!identity.user) return <LoginGate />;
  async function markRead(id) {
    setReading(id);
    setNotificationError(null);
    try {
      await api(`/notifications/${encodeURIComponent(id)}/read`, { method: "POST", body: {} });
      refreshNotifications();
    } catch (error) { setNotificationError(error); }
    finally { setReading(null); }
  }
  return (
    <>
      <div className="skill-page-heading">
        <div>
          <h1>我的投稿</h1>
          <p>继续完善草稿，管理已发布的版本。</p>
        </div>
        <Link to="/skills/new" className="skill-button">
          投稿技能
        </Link>
      </div>
      {(notifications?.loading || notifications?.error || notifications?.data?.items?.length > 0) && (
        <section className="skill-notifications" aria-label="版本通知">
          <h2>版本通知</h2>
          <Feedback {...notifications} onRetry={refreshNotifications} />
          {notificationError && <p role="alert" className="skill-inline-error">{notificationError.message}</p>}
          {notifications.data?.items?.map(item => <div className="skill-notification" key={item.id}>
            <div><Link to={`/skills/submissions/${encodeURIComponent(item.submissionId)}`}>{item.decision === "unlist" ? "版本已停止分发" : item.decision === "approve" ? "投稿已发布" : item.decision === "reject" ? "投稿需要修改" : "状态已更新"}</Link>
              <p>{item.reason || "打开稿件查看详情。"}</p>
              <span className="skill-muted">{new Date(item.createdAt).toLocaleString("zh-CN")}</span>
            </div>
            {item.readAt ? <span className="skill-muted">已读</span> : <button className="skill-button ghost small" disabled={reading === item.id} onClick={() => markRead(item.id)}>标为已读</button>}
          </div>)}
        </section>
      )}
      <Feedback
        {...state}
        onRetry={() => setReload((value) => value + 1)}
        empty={
          state.data?.items?.length === 0
            ? {
                title: "还没有投稿",
                copy: "上传技能文件，或让你的 AI 助手帮你准备。",
              }
            : null
        }
      />
      <div className="skill-submission-list">
        {state.data?.items?.map((item) => (
          <Link
            className="skill-submission-row"
            to={`/skills/submissions/${encodeURIComponent(item.submissionId)}`}
            key={item.submissionId}
          >
            <div>
              <h2>{item.metadata.name}</h2>
              <p>{item.metadata.description}</p>
              <span className="skill-muted">{item.metadata.versionLabel}</span>
            </div>
            <span className={"skill-status " + item.status}>
              {statusLabel(item.status)}
            </span>
          </Link>
        ))}
      </div>
    </>
  );
}

export function SubmissionEditor({ api, identity, service }) {
  const { submissionId } = useParams(),
    [params] = useSearchParams(),
    navigate = useNavigate();
  const [draft, setDraft] = useState(null),
    [form, setForm] = useState(emptyForm),
    [dirty, setDirty] = useState(false);
  const [upload, setUpload] = useState(null),
    [confirmUpload, setConfirmUpload] = useState(false),
    [preview, setPreview] = useState(null);
  const [tab, setTab] = useState("file"),
    [loading, setLoading] = useState(
      Boolean(submissionId || params.get("from")),
    ),
    [busy, setBusy] = useState(""),
    [error, setError] = useState(null),
    [notice, setNotice] = useState("");
  const [createKey, setCreateKey] = useState(() => crypto.randomUUID()),
    [submitKeys, setSubmitKeys] = useState({});
  useEffect(() => {
    if (!identity.user) return;
    const source = submissionId || params.get("from");
    setDraft(null);
    setPreview(null);
    setUpload(null);
    setConfirmUpload(false);
    setError(null);
    setDirty(false);
    setTab("file");
    setNotice("");
    setSubmitKeys({});
    if (!submissionId) setCreateKey(crypto.randomUUID());
    if (!source) {
      setForm(emptyForm);
      setLoading(false);
      return;
    }
    const abort = new AbortController();
    setLoading(true);
    api(`/submissions/${encodeURIComponent(source)}`, { signal: abort.signal })
      .then((value) => {
        if (abort.signal.aborted) return;
        if (submissionId) setDraft(value);
        if (submissionId && !["submitted", "published", "approved"].includes(value.status)) {
          const normalized = splitRequirements(value.metadata);
          setDirty(normalized.requirements.length !== (value.metadata.requirements || []).length);
        }
        setForm(
          toForm({
            ...value.metadata,
            ...(submissionId
              ? {}
              : { skillId: value.skillId, versionLabel: "" }),
          }),
        );
        setLoading(false);
      })
      .catch((value) => {
        if (value.name !== "AbortError") {
          setError(value);
          setLoading(false);
        }
      });
    return () => abort.abort();
  }, [api, identity.user, submissionId, params.get("from")]);

  if (identity.loading) return <Feedback loading />;
  if (submissionId && identity.error && identity.error.status !== 401)
    return <IdentityError identity={identity} />;
  if ((submissionId || params.get("from")) && !identity.user)
    return (
      <LoginGate>登录后，可以上传技能或查看 AI 助手为你准备的稿件。</LoginGate>
    );
  if (loading) return <Feedback loading />;
  const locked = ["submitted", "published", "approved"].includes(draft?.status);
  const publishingEnabled = service.data?.publishingEnabled === true;
  function edit(name, value) {
    setForm((current) => ({ ...current, [name]: value }));
    setDirty(true);
    setPreview(null);
    setNotice("");
    setConfirmUpload(false);
  }
  async function run(name, action) {
    if (!publishingEnabled) {
      setError(new Error("投稿暂未开放，请稍后再试。"));
      return;
    }
    setBusy(name);
    setError(null);
    setNotice("");
    try {
      await action();
    } catch (value) {
      setError(value);
      if (value.status === 409) setPreview(null);
    } finally {
      setBusy("");
    }
  }
  async function persist() {
    let current = draft;
    if (!current)
      current = await api("/submissions", {
        method: "POST",
        body: {
          ...metadataFromForm(form),
          ...(form.skillId ? { skillId: form.skillId } : {}),
        },
        key: createKey,
      });
    else if (dirty)
      current = await api(`/submissions/${current.submissionId}`, {
        method: "PATCH",
        body: {
          revision: current.revision,
          ...metadataFromForm(form),
          ...(current.skillId ? { skillId: current.skillId } : {}),
        },
      });
    setDraft(current);
    setDirty(false);
    return current;
  }
  async function save() {
    await run("保存中", async () => {
      let current = await persist();
      if (upload) {
        if (!confirmUpload) throw new Error("请先确认将上传的文件。");
        const body = new FormData();
        body.append("revision", String(current.revision));
        body.append("file", upload.file);
        current = await api(`/submissions/${current.submissionId}/uploads`, {
          method: "POST",
          body,
        });
        setDraft(current);
        setUpload(null);
        setConfirmUpload(false);
      }
      setPreview(null);
      setNotice("草稿已保存，尚未公开发布。");
      if (!submissionId)
        navigate(
          `/skills/submissions/${encodeURIComponent(current.submissionId)}`,
          { replace: true },
        );
    });
  }
  async function validate() {
    await run("检查中", async () => {
      const current = await api(`/submissions/${draft.submissionId}/validate`, {
        method: "POST",
        body: { revision: draft.revision },
      });
      setDraft(current);
      setPreview(await api(`/submissions/${draft.submissionId}/preview`));
    });
  }
  async function submit() {
    await run("正在发布", async () => {
      const key = submitKeys[preview.previewDigest] || crypto.randomUUID();
      setSubmitKeys((current) => ({
        ...current,
        [preview.previewDigest]: key,
      }));
      const current = await api(`/submissions/${draft.submissionId}/submit`, {
        method: "POST",
        key,
        body: {
          revision: preview.revision,
          previewDigest: preview.previewDigest,
        },
      });
      setDraft(current);
      setPreview(null);
      setNotice("已发布到技能市场。");
    });
  }
  return (
    <>
      <Link className="skill-back" to="/skills/mine">
        返回我的投稿
      </Link>
      <div className="skill-page-heading">
        <div>
          <h1>
            {draft
              ? draft.metadata.name
              : form.skillId
                ? "发布新版本"
                : "投稿技能"}
          </h1>
          <p>分享可复用的创作方法和使用示例。</p>
        </div>
        {draft && (
          <span className={"skill-status " + draft.status}>
            {statusLabel(draft.status)}
          </span>
        )}
      </div>
      {!draft && !form.skillId && (
        <div className="skill-tabs" role="tablist" aria-label="投稿方式">
          <button
            role="tab"
            aria-selected={tab === "file"}
            onClick={() => setTab("file")}
          >
            上传文件
          </button>
          <button
            role="tab"
            aria-selected={tab === "agent"}
            onClick={() => setTab("agent")}
          >
            通过对话上传
          </button>
        </div>
      )}
      {tab === "agent" && !draft ? (
        <section className="skill-agent-upload">
          <h2>让 AI 助手帮你投稿</h2>
          <p>
            把下面的指令发给 BeefTV 助手、Codex 或其他支持读取 Skill 的 AI
            助手。
          </p>
          <pre>{publishingInstruction()}</pre>
          <CopyButton value={publishingInstruction()}>复制投稿指令</CopyButton>
          <p className="skill-muted">
            外部助手会引导你在浏览器登录授权。上传草稿和公开发布前，都会请你确认内容。无需安装 BeefTV 桌面端。
          </p>
          <Link className="skill-text-link" to="/skills/mine">
            查看助手创建的稿件
          </Link>
        </section>
      ) : !identity.user ? (
        identity.error?.status !== 401 ? (
          <IdentityError identity={identity} />
        ) : (
          <LoginGate>
            登录后，可以上传技能或查看 AI 助手为你准备的稿件。
          </LoginGate>
        )
      ) : (
        <>
          {error && (
            <div role="alert" className="skill-inline-error">
              {error.message}
              {error.status === 409 && (
                <button onClick={() => window.location.reload()}>
                  重新读取稿件
                </button>
              )}
            </div>
          )}
          {notice && (
            <p role="status" className="skill-notice">
              {notice}
            </p>
          )}
          {draft?.reviewReason && (
            <div className="skill-review-reason">
              <h2>审核意见</h2>
              <p>{draft.reviewReason}</p>
            </div>
          )}
          {form.skillId && !draft && <p className="skill-notice">发布新版本不会改动已发布的旧版本。请填写新的版本号并上传本次文件。</p>}
          {locked ? (
            <section className="skill-section">
              <h2>{draft.metadata.name}</h2>
              <p>{draft.metadata.description}</p>
              <Requirements items={draft.metadata.requirements} notes={draft.metadata.requirementNotes} />
              <FileList files={draft.files} />
              <Showcase items={draft.metadata.showcase} />
              {draft.status === "submitted" ? (
                <button
                  className="skill-button secondary"
                  disabled={!!busy || !publishingEnabled}
                  onClick={() =>
                    run("撤回中", async () => {
                      setDraft(
                        await api(
                          `/submissions/${draft.submissionId}/withdraw`,
                          {
                            method: "POST",
                            body: { revision: draft.revision },
                          },
                        ),
                      );
                      setNotice("已撤回，可以继续修改。");
                    })
                  }
                >
                  撤回并修改
                </button>
              ) : (
                <div className="skill-actions">
                  <Link
                    className="skill-button"
                    to={`/skills/new?from=${encodeURIComponent(draft.submissionId)}`}
                  >
                    发布新版本
                  </Link>
                  <Link
                    className="skill-button secondary"
                    to={`/skills/${encodeURIComponent(draft.skillId)}${draft.releaseId ? `?release=${encodeURIComponent(draft.releaseId)}` : ""}`}
                  >
                    查看市场页面
                  </Link>
                </div>
              )}
            </section>
          ) : (
            <form
              onSubmit={(event) => {
                event.preventDefault();
                save();
              }}
            >
              <fieldset disabled={!!busy || !publishingEnabled} className="skill-form-grid">
                <div className="skill-form-fields">
                  <label>
                    技能名称
                    <input
                      required
                      maxLength="120"
                      value={form.name}
                      onChange={(event) => edit("name", event.target.value)}
                      placeholder="用一句话说清技能做什么"
                    />
                  </label>
                  <label>
                    使用说明
                    <textarea
                      required
                      rows="4"
                      maxLength="1024"
                      value={form.description}
                      onChange={(event) =>
                        edit("description", event.target.value)
                      }
                      placeholder="需要用户提供什么，会得到什么，适合哪些场景"
                    />
                  </label>
                  <div className="skill-form-pair">
                    <label>
                      版本
                      <input
                        required
                        maxLength="40"
                        value={form.versionLabel}
                        onChange={(event) =>
                          edit("versionLabel", event.target.value)
                        }
                        placeholder="1.0.0"
                      />
                    </label>
                    <label>
                      许可证
                      <input
                        required
                        value={form.license}
                        onChange={(event) =>
                          edit("license", event.target.value)
                        }
                        placeholder="例如 CC-BY-4.0"
                      />
                    </label>
                  </div>
                  <label>
                    原作或来源链接，可选
                    <input
                      type="url"
                      value={form.sourceUrl}
                      onChange={(event) =>
                        edit("sourceUrl", event.target.value)
                      }
                      placeholder="https://"
                    />
                  </label>
                  <label>
                    最低客户端版本，可选
                    <input
                      value={form.minClientVersion}
                      onChange={event => edit('minClientVersion', event.target.value)}
                      placeholder='例如 1.8.0'
                    />
                  </label>
                  <fieldset className="skill-capability-choices">
                    <legend>需要的能力</legend>
                    <p className="skill-muted">只勾选技能实际需要的能力。使用者需要自行配置相应模型。</p>
                    {(service.data?.capabilities || []).map(item => <label key={item.id} className="skill-check">
                      <input type="checkbox" checked={form.requirements.includes(item.id)} onChange={event => edit("requirements", event.target.checked ? [...form.requirements, item.id] : form.requirements.filter(id => id !== item.id))} />
                      <span>{item.label}{item.description && <small>{item.description}</small>}</span>
                    </label>)}
                  </fieldset>
                  <label>
                    使用条件补充，可选
                    <textarea
                      rows="3"
                      maxLength="1000"
                      value={form.requirementNotes}
                      onChange={(event) =>
                        edit("requirementNotes", event.target.value)
                      }
                      placeholder="例如：准备清晰的产品图片；建议使用的模型和费用范围"
                    />
                  </label>
                  <label>
                    成果示例链接，每行一个，可选
                    <textarea
                      rows="3"
                      value={form.showcase}
                      onChange={(event) => edit("showcase", event.target.value)}
                      placeholder="你有权公开的图片或视频地址"
                    />
                  </label>
                </div>
                <div className="skill-upload-column">
                  <section className="skill-upload">
                    <h2>技能文件</h2>
                    <p>
                      选择 Markdown 或 ZIP。ZIP 中应有
                      SKILL.md，可附带说明、脚本和资源文件。
                    </p>
                    <label className="skill-file-input">
                      选择文件
                      <input
                        type="file"
                        accept=".md,.zip,text/markdown,application/zip"
                        onChange={(event) => {
                          const file = event.target.files?.[0];
                          setPreview(null);
                          setUpload(null);
                          setConfirmUpload(false);
                          if (file)
                            run("读取文件", async () =>
                              setUpload(await prepareUpload(file)),
                            );
                        }}
                      />
                    </label>
                    <p className="skill-muted">
                      最多 100 MB。请移除密钥和私人素材。
                    </p>
                    {upload && (
                      <>
                        <h3>即将上传的文件</h3>
                        <FileList files={upload.files} />
                        <label className="skill-check">
                          <input
                            type="checkbox"
                            checked={confirmUpload}
                            onChange={(event) =>
                              setConfirmUpload(event.target.checked)
                            }
                          />
                          我确认将这些文件上传为私有草稿，并有权使用其中的内容。
                        </label>
                      </>
                    )}
                    {!upload && draft?.files?.length > 0 && (
                      <FileList files={draft.files} />
                    )}
                  </section>
                  <p className="skill-muted">
                    保存只创建私有草稿。检查通过后，你可以预览并确认发布。
                  </p>
                </div>
              </fieldset>
              <div className="skill-actions">
                <button
                  className="skill-button"
                  disabled={!publishingEnabled || !!busy || (upload && !confirmUpload)}
                  type="submit"
                >
                  {busy || (upload ? "保存草稿并上传" : "保存草稿")}
                </button>
                {draft?.files?.length > 0 && (
                  <button
                    className="skill-button secondary"
                    type="button"
                    disabled={!publishingEnabled || !!busy || dirty || !!upload}
                    onClick={validate}
                  >
                    检查并预览
                  </button>
                )}
              </div>
              {(dirty || upload) && draft && (
                <p className="skill-muted">保存修改后，可以重新检查和预览。</p>
              )}
            </form>
          )}
          {preview && (
            <section className="skill-preview">
              <p className="skill-eyebrow">发布前最后确认</p>
              <h2>{preview.metadata.name}</h2>
              <p>{preview.metadata.description}</p>
              <dl className="skill-facts">
                <div>
                  <dt>版本</dt>
                  <dd>{preview.metadata.versionLabel}</dd>
                </div>
                <div>
                  <dt>许可证</dt>
                  <dd>{preview.metadata.license}</dd>
                </div>
              </dl>
              <Requirements items={preview.metadata.requirements} notes={preview.metadata.requirementNotes} />
              <FileList files={preview.files} />
              <Showcase items={preview.metadata.showcase} />
              {preview.warnings?.length > 0 && (
                <ul className="skill-warnings">
                  {preview.warnings.map((warning, index) => (
                    <li key={index}>
                      {typeof warning === "string" ? warning : warning.message}
                    </li>
                  ))}
                </ul>
              )}
              <p>确认发布后，以上说明、示例和技能文件会立即在技能市场公开展示和提供下载。</p>
              <button
                className="skill-button"
                disabled={!publishingEnabled || !!busy || dirty || !!upload}
                onClick={submit}
              >
                {busy || "确认以上内容并发布"}
              </button>
            </section>
          )}
        </>
      )}
    </>
  );
}
