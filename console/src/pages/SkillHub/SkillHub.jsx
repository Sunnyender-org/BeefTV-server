import React, { useEffect, useMemo, useState } from "react";
import {
  Link,
  NavLink,
  Route,
  Routes,
  useLocation,
  useParams,
  useSearchParams,
} from "react-router-dom";
import { readCachedUser } from "../../helpers/user-session";
import {
  archiveURL,
  authorName,
  BEEFTV_TARGET,
  COMPATIBILITY_TARGETS,
  compatibilityFor,
  createSkillHubAPI,
  installURL,
  releaseTags,
  readReleaseCompatibility,
  safeWebURL,
} from "./api.mjs";
import {
  Compatibility,
  CopyButton,
  Feedback,
  FileList,
  ReleaseMeta,
  Requirements,
  PublishingAvailability,
  Showcase,
} from "./common";
import { MySubmissions, SubmissionEditor } from "./SubmissionEditor";
import { Authorization } from "./management";
import { beefTVDocsOrigin, isBeefTVCNHost, siteBrand } from "../../helpers/site-brand";
import "./skillhub.css";

export default function SkillHub() {
  const api = useMemo(
    () => createSkillHubAPI({ userId: () => readCachedUser()?.id }),
    [],
  );
  const [identity, setIdentity] = useState({ loading: true });
  const location = useLocation();
  const [service, setService] = useState({ loading: true });
  const [serviceReload, setServiceReload] = useState(0);
  const [notifications, setNotifications] = useState({ loading: true });
  const [notificationReload, setNotificationReload] = useState(0);
  useEffect(() => {
    const abort = new AbortController();
    setService({ loading: true });
    api("/availability", { signal: abort.signal }).then(data => {
      if (!abort.signal.aborted) setService({ data });
    }).catch(error => { if (!abort.signal.aborted) setService({ error }); });
    return () => abort.abort();
  }, [api, serviceReload]);
  useEffect(() => {
    if (!identity.user) return;
    const abort = new AbortController();
    setNotifications({ loading: true });
    api("/notifications", { signal: abort.signal }).then(data => {
      if (!abort.signal.aborted) setNotifications({ data });
    }).catch(error => { if (!abort.signal.aborted) setNotifications({ error }); });
    return () => abort.abort();
  }, [api, identity.user, location.pathname, notificationReload]);
  useEffect(() => {
    const abort = new AbortController();
    api("/session", { signal: abort.signal })
      .then((user) => setIdentity({ user }))
      .catch((error) => {
        if (error.name !== "AbortError") setIdentity({ error, user: null });
      });
    return () => abort.abort();
  }, [api]);
  useEffect(() => {
    document.title = "技能市场 · BeefTV";
  }, []);
  return (
    <div className="skill-hub" lang="zh-CN">
      <a className="skill-skip" href="#skill-main">
        跳到正文
      </a>
      <header className="skill-header">
        <a className="skill-brand" href="/" aria-label="BeefTV 首页">
          <img src="/assets/beeftv-logo.svg" alt="" width="730" height="164" />
        </a>
        <nav className="skill-nav" aria-label="技能导航">
          <NavLink to="/skills" end>
            技能市场
          </NavLink>
          <NavLink to="/skills/mine">我的投稿{notifications.data?.unreadCount > 0 && <span className="skill-notification-count" aria-label={`${notifications.data.unreadCount} 条未读通知`}>{notifications.data.unreadCount}</span>}</NavLink>
        </nav>
        <div className="skill-header-actions">
          <Link className="skill-button ghost small" to="/skills/new">
            投稿技能
          </Link>
          <span className="skill-header-divider" aria-hidden="true" />
          <a className="skill-button small" href="/console">
            账户中心
          </a>
        </div>
      </header>
      <main id="skill-main" className="skill-main">
        <PublishingAvailability service={service} onRetry={() => setServiceReload(value => value + 1)} />
        {identity.user?.localPreview && (
          <p className="skill-local-preview">
            本地演示，数据和操作仅用于界面验证。
          </p>
        )}
        <Routes>
          <Route index element={<Catalog api={api} />} />
          <Route
            path="mine"
            element={<MySubmissions api={api} identity={identity} notifications={notifications} refreshNotifications={() => setNotificationReload(value => value + 1)} />}
          />
          <Route
            path="new"
            element={<SubmissionEditor api={api} identity={identity} service={service} />}
          />
          <Route
            path="submissions/:submissionId"
            element={<SubmissionEditor api={api} identity={identity} service={service} />}
          />
          <Route
            path="authorize"
            element={<Authorization api={api} identity={identity} service={service} />}
          />
          <Route
            path=":skillId"
            element={<SkillDetail api={api} identity={identity} service={service} />}
          />
          <Route
            path="*"
            element={
              <Feedback
                empty={{
                  title: "页面不存在",
                  copy: "请返回技能市场继续浏览。",
                }}
              />
            }
          />
        </Routes>
      </main>
      <footer className="skill-footer">
        <div className="skill-footer-top">
          <a className="skill-brand" href="/" aria-label="BeefTV 首页">
            <img src="/assets/beeftv-logo.svg" alt="" width="730" height="164" />
          </a>
          <nav aria-label="页脚导航">
            <a href="/">首页</a>
            <a href="/help">使用指南</a>
            <a
              href={`${beefTVDocsOrigin()}/docs/overview/user-guide`}
              target="_blank"
              rel="noopener noreferrer"
            >
              用户指南
            </a>
            <a href="/#download">下载 BeefTV</a>
            <a href="/console">账户中心</a>
            <a
              href="https://github.com/Sunnyender-org/BeefTV-server"
              target="_blank"
              rel="noopener noreferrer"
            >
              服务端开源代码
            </a>
          </nav>
        </div>
        {isBeefTVCNHost() ? (
          <p className="skill-footer-legal">
            <span>© 上海博文思智能科技有限公司</span>
            <a
              href="https://beian.miit.gov.cn/"
              target="_blank"
              rel="noopener noreferrer"
            >
              沪ICP备2026063390号-1
            </a>
          </p>
        ) : null}
      </footer>
    </div>
  );
}

function Catalog({ api }) {
  const [params, setParams] = useSearchParams();
  const q = params.get("q") || "",
    page = Math.max(1, Number(params.get("page")) || 1);
  const [search, setSearch] = useState(q),
    [state, setState] = useState({ loading: true }),
    [reload, setReload] = useState(0);
  useEffect(() => {
    const abort = new AbortController();
    setState({ loading: true });
    api(`/catalog?${new URLSearchParams({ q, page, pageSize: 12 })}`, {
      signal: abort.signal,
    })
      .then((data) => { if (!abort.signal.aborted) setState({ data }); })
      .catch((error) => {
        if (!abort.signal.aborted) setState({ error });
      });
    return () => abort.abort();
  }, [api, q, page, reload]);
  useEffect(() => setSearch(q), [q]);
  const [suggestions, setSuggestions] = useState([]);
  useEffect(() => {
    if (q || !state.data?.items?.length) return;
    const count = new Map();
    for (const item of state.data.items)
      for (const tag of releaseTags(item)) count.set(tag, (count.get(tag) || 0) + 1);
    setSuggestions(
      [...count.entries()]
        .sort((a, b) => b[1] - a[1])
        .slice(0, 6)
        .map(([tag]) => tag),
    );
  }, [q, state.data]);
  const go = (value) => setParams(value ? { q: value } : {});
  const items = state.data?.items || [];
  const pages = state.data
    ? Math.max(1, Math.ceil(state.data.total / (state.data.pageSize || 12)))
    : 1;
  return (
    <>
      <section
        className={q ? "skill-hero compact" : "skill-hero"}
        aria-labelledby="skill-hero-title"
      >
        <div className="skill-atmosphere" aria-hidden="true">
          <div className="skill-atmosphere-grid" />
          <div className="skill-atmosphere-light" />
          <div className="skill-atmosphere-orbit" />
          <div className="skill-atmosphere-orbit two" />
        </div>
        <h1 id="skill-hero-title">
          <span>好方法，</span>
          <span className="skill-accent">直接带进画布。</span>
        </h1>
        <p className="skill-hero-copy">
          分镜、采访整理、审片清单，由创作者分享，安装到画布即可使用。
        </p>
        <form
          className="skill-search"
          role="search"
          onSubmit={(event) => {
            event.preventDefault();
            go(search.trim());
          }}
        >
          <label htmlFor="skill-query">搜索技能</label>
          <svg className="skill-search-icon" viewBox="0 0 24 24" aria-hidden="true">
            <circle cx="11" cy="11" r="7" />
            <path d="m20 20-3.5-3.5" />
          </svg>
          <input
            id="skill-query"
            value={search}
            onChange={(event) => setSearch(event.target.value)}
            placeholder="搜索技能，比如“分镜”"
            type="search"
            autoComplete="off"
          />
          <button className="skill-button">搜索</button>
        </form>
        {suggestions.length > 0 && (
          <div className="skill-suggestions" aria-label="常用标签">
            {suggestions.map((tag) => (
              <button
                key={tag}
                type="button"
                aria-pressed={q === tag}
                onClick={() => go(q === tag ? "" : tag)}
              >
                {tag}
              </button>
            ))}
          </div>
        )}
      </section>
      <section className="skill-results" aria-live="polite">
        <div className="skill-results-meta">
          <h2>{q ? `“${q}”` : "全部技能"}</h2>
          {state.data && <span>{state.data.total} 个技能</span>}
          {q && (
            <button type="button" className="skill-clear" onClick={() => go("")}>
              清除搜索
            </button>
          )}
        </div>
        {state.loading ? (
          <div className="skill-catalog" aria-busy="true" aria-label="正在加载">
            {[0, 1, 2].map((i) => (
              <div key={i} className="skill-card skeleton">
                <div className="skill-card-cover" />
                <div className="skill-card-body">
                  <span />
                  <span />
                  <span />
                </div>
              </div>
            ))}
          </div>
        ) : (
          <Feedback
            {...state}
            onRetry={() => setReload((value) => value + 1)}
            empty={
              items.length === 0
                ? {
                    title: q ? "没有找到匹配的技能" : "技能正在准备中",
                    copy: q
                      ? "换个关键词，或看看全部技能。"
                      : "公开的技能会出现在这里。你也可以分享自己的方法。",
                  }
                : null
            }
          />
        )}
        {items.length > 0 && (
          <div className="skill-catalog">
            {items.map((release, index) => {
              const media = safeWebURL(release.showcase?.[0]?.url);
              const tags = releaseTags(release);
              return (
                <Link
                  key={release.releaseId}
                  to={`/skills/${encodeURIComponent(release.skillId)}`}
                  className="skill-card"
                >
                  <div className={media ? "skill-card-cover has-media" : "skill-card-cover"}>
                    {media ? (
                      release.showcase[0].type === "video" ? (
                        <video src={media} preload="none" muted />
                      ) : (
                        <img
                          src={media}
                          alt={release.showcase[0].caption || ""}
                          loading="lazy"
                          referrerPolicy="no-referrer"
                        />
                      )
                    ) : (
                      <>
                        <span className="skill-card-index">
                          {String((page - 1) * (state.data.pageSize || 12) + index + 1).padStart(2, "0")}
                        </span>
                        <span className="skill-card-kind">{tags[0] || "创作方法"}</span>
                      </>
                    )}
                  </div>
                  <div className="skill-card-body">
                    <h3>{release.name}</h3>
                    <p>{release.description}</p>
                    {tags.length > 0 && (
                      <ul className="skill-tags" aria-label="标签">
                        {tags.slice(0, 3).map((tag) => (
                          <li key={tag}>{tag}</li>
                        ))}
                      </ul>
                    )}
                    <div className="skill-card-byline">
                      <span>{authorName(release.author)}</span>
                      <span className="skill-card-cta">
                          查看
                          <svg viewBox="0 0 24 24" aria-hidden="true">
                            <path d="M5 12h14M13 6l6 6-6 6" />
                          </svg>
                      </span>
                    </div>
                  </div>
                </Link>
              );
            })}
          </div>
        )}
        {items.length > 0 && pages > 1 && (
          <nav className="skill-pagination" aria-label="分页">
            <button
              disabled={page === 1}
              onClick={() => setParams({ ...(q ? { q } : {}), page: page - 1 })}
            >
              上一页
            </button>
            <span>
              {page} / {pages}
            </span>
            <button
              disabled={page >= pages}
              onClick={() => setParams({ ...(q ? { q } : {}), page: page + 1 })}
            >
              下一页
            </button>
          </nav>
        )}
      </section>
    </>
  );
}

function SkillDetail({ api, identity, service }) {
  const { skillId } = useParams(),
    [params, setParams] = useSearchParams();
  const [state, setState] = useState({ loading: true }),
    [reload, setReload] = useState(0);
  const [unlisted, setUnlisted] = useState(false);
  const [compatibility, setCompatibility] = useState({ key: "", checks: {} });
  const [compatibilityReload, setCompatibilityReload] = useState(0);
  useEffect(() => {
    const abort = new AbortController();
    setState({ loading: true });
    setUnlisted(false);
    api(`/skills/${encodeURIComponent(skillId)}`, { signal: abort.signal })
      .then((data) => { if (!abort.signal.aborted) setState({ data }); })
      .catch((error) => {
        if (!abort.signal.aborted) setState({ error });
      });
    return () => abort.abort();
  }, [api, skillId, reload]);
  const releases = state.data?.releases || [],
    requestedRelease = params.get('release'),
    release = requestedRelease ? releases.find(item => item.releaseId === requestedRelease) : releases[0];
  useEffect(() => {
    if (!release?.name) return undefined;
    document.title = `${release.name} · 技能市场 · BeefTV`;
    return () => {
      document.title = window.location.pathname.startsWith("/skills")
        ? "技能市场 · BeefTV"
        : siteBrand().title;
    };
  }, [release?.name]);
  const compatibilityKey = release ? `${release.skillId}/${release.releaseId}` : "";
  useEffect(() => {
    if (!release) return;
    const abort = new AbortController();
    setCompatibility({ key: compatibilityKey, checks: {} });
    const update = (target, value) => {
      if (abort.signal.aborted) return;
      setCompatibility((previous) => previous.key === compatibilityKey
        ? { ...previous, checks: { ...previous.checks, [target]: value } }
        : previous);
    };
    for (const target of COMPATIBILITY_TARGETS) {
      readReleaseCompatibility(api, release, target, { signal: abort.signal })
        .then((data) => update(target, data))
        .catch((error) => update(target, { error }));
    }
    return () => abort.abort();
  }, [api, compatibilityKey, compatibilityReload]);
  const checks = compatibility.key === compatibilityKey ? compatibility.checks : {};
  if (state.data && requestedRelease && !release) return <>
    <Feedback empty={{title:'该版本暂不可安装',copy:'这个链接指定的版本已停止分发或不存在。'}} />
    <Link className='skill-text-link' to={`/skills/${encodeURIComponent(skillId)}`}>查看其他可用版本</Link>
  </>;
  if (!release)
    return (
      <Feedback
        {...state}
        onRetry={() => setReload((value) => value + 1)}
        empty={
          state.data
            ? {
                title: "该技能暂不可安装",
                copy: "作者可能正在更新，请稍后再来。",
              }
            : null
        }
      />
    );
  if (unlisted) return <section className='skill-login'><h1>此版本已停止分发</h1><p>{release.name} {release.versionLabel} 已停止公开展示和下载，用户已有的本地副本会保留。</p><Link className='skill-text-link' to='/skills'>返回技能市场</Link></section>;
  const link = `${window.location.origin}/skills/${encodeURIComponent(skillId)}?release=${encodeURIComponent(release.releaseId)}`;
  const beeftv = compatibilityFor(checks, BEEFTV_TARGET);
  return (
    <div className="skill-detail">
      <header className="skill-detail-hero">
        <div className="skill-atmosphere soft" aria-hidden="true">
          <div className="skill-atmosphere-grid" />
          <div className="skill-atmosphere-light" />
        </div>
        <Link className="skill-back" to="/skills">
          <svg viewBox="0 0 24 24" aria-hidden="true">
            <path d="M19 12H5M11 18l-6-6 6-6" />
          </svg>
          技能市场
        </Link>
        <p className="skill-eyebrow">
          {authorName(release.author)}
          <span aria-hidden="true">·</span>
          {release.versionLabel}
        </p>
        <h1>{release.name}</h1>
        <p className="skill-detail-lede">{release.description}</p>
        {releaseTags(release).length > 0 && (
          <ul className="skill-tags" aria-label="标签">
            {releaseTags(release).map((tag) => (
              <li key={tag}>
                <Link to={`/skills?${new URLSearchParams({ q: tag })}`}>{tag}</Link>
              </li>
            ))}
          </ul>
        )}
      </header>
      <div className="skill-detail-layout">
        <article className="skill-detail-content">
          <Showcase items={release.showcase} />
          <section className="skill-section">
            <h2>开始之前</h2>
            <Requirements items={release.requirements} notes={release.requirementNotes} />
            {!beeftv.loading && !beeftv.error && beeftv.status !== "unsupported" && (
              <p className="skill-muted">
                安装后，在 BeefTV 助手中选择这个技能，按提示提供素材和创作要求。
              </p>
            )}
          </section>
          <section className="skill-section">
            <h2>适用环境</h2>
            <Compatibility checks={checks} onRetry={() => setCompatibilityReload((value) => value + 1)} />
          </section>
          <section className="skill-section">
            <h2>包内文件</h2>
            <FileList files={release.files} />
          </section>
          {safeWebURL(release.sourceUrl) && (
            <a
              className="skill-text-link"
              href={safeWebURL(release.sourceUrl)}
              target="_blank"
              rel="noreferrer"
            >
              查看来源与原作 ↗
            </a>
          )}
        </article>
        <aside className="skill-install-panel" aria-label="安装">
          {beeftv.loading || beeftv.error ? (
            <>
              <p className="skill-muted" role="status">
                {beeftv.loading ? "正在检查 BeefTV 使用条件" : "暂时无法检查 BeefTV 使用条件，请重试。"}
              </p>
              <a className="skill-button ghost block" href={archiveURL(release)} download>下载此版本 ZIP</a>
            </>
          ) : beeftv.status === "unsupported" ? (
            <>
              <p className="skill-install-blocked" role="note">
                <strong>暂不能在 BeefTV 中使用</strong>
                {beeftv.reason && <span>{beeftv.reason}</span>}
              </p>
              <a className="skill-button ghost block" href={archiveURL(release)} download>
                下载此版本 ZIP
                <svg viewBox="0 0 24 24" aria-hidden="true">
                  <path d="M12 4v12M6 10l6 6 6-6M5 20h14" />
                </svg>
              </a>
            </>
          ) : (
            <>
              <a className="skill-button block" href={installURL(release)}>
                在 BeefTV 中安装
                <svg viewBox="0 0 24 24" aria-hidden="true">
                  <path d="M5 12h14M13 6l6 6-6 6" />
                </svg>
              </a>
              <p className="skill-muted">打开客户端，查看版本和使用条件后再安装。</p>
            </>
          )}
          <ReleaseMeta release={release} />
          {releases.length > 1 && (
            <label className="skill-version">
              <span>其他版本</span>
              <select
                value={release.releaseId}
                onChange={(event) => {
                  const next = new URLSearchParams(params);
                  next.set("release", event.target.value);
                  setParams(next);
                }}
              >
                {releases.map((item) => (
                  <option key={item.releaseId} value={item.releaseId}>
                    {item.versionLabel}
                  </option>
                ))}
              </select>
            </label>
          )}
          {!beeftv.loading && !beeftv.error && beeftv.status !== "unsupported" && (
            <details className="skill-disclosure">
              <summary>
                没有打开 BeefTV？<span aria-hidden="true">+</span>
              </summary>
              <div className="skill-install-fallback">
                <p>打开 BeefTV 侧栏“技能”，搜索“{release.name}”并确认版本后安装。</p>
                <p>也可下载此版本 ZIP，在“技能”页面点击“导入文件”。</p>
                <a className="skill-text-link" href={archiveURL(release)} download>
                  下载技能 ZIP
                </a>
                <a className="skill-text-link" href="/#download">
                  下载 BeefTV
                </a>
              </div>
            </details>
          )}
          <div className="skill-share">
            <CopyButton value={link}>复制分享链接</CopyButton>
          </div>
          {identity.user?.isAdmin && (
            <UnlistRelease api={api} release={release} enabled={service.data?.publishingEnabled} onUnlisted={() => setUnlisted(true)} />
          )}
        </aside>
      </div>
    </div>
  );
}

function UnlistRelease({ api, release, enabled, onUnlisted }) {
  const [reason, setReason] = useState(""),
    [busy, setBusy] = useState(false),
    [error, setError] = useState(null),
    [done, setDone] = useState(false);
  async function unlist() {
    setBusy(true);
    setError(null);
    try {
      await api(
        `/admin/skills/${encodeURIComponent(release.skillId)}/releases/${encodeURIComponent(release.releaseId)}/unlist`,
        { method: "POST", body: { reason } },
      );
      setDone(true);
      onUnlisted();
    } catch (value) {
      setError(value);
    } finally {
      setBusy(false);
    }
  }
  return (
    <details className="skill-admin-unlist">
      <summary>管理此版本</summary>
      {done ? (
        <p role="status">此版本已停止分发，用户已有的本地副本会保留。</p>
      ) : (
        <>
          <p>
            停止分发 {release.name} {release.versionLabel}
            ，用户已有的本地副本会保留。
          </p>
          <label>
            原因
            <textarea
              value={reason}
              onChange={(event) => setReason(event.target.value)}
              rows="2"
            />
          </label>
          {error && (
            <p role="alert" className="skill-inline-error">
              {error.message}
            </p>
          )}
          <button
            className="skill-button secondary"
            disabled={!enabled || !reason.trim() || busy}
            onClick={unlist}
          >
            {busy ? "处理中" : "确认停止分发此版本"}
          </button>
        </>
      )}
    </details>
  );
}
