import React, { useEffect, useRef, useState } from "react";
import { Link, useLocation } from "react-router-dom";
import { saveAuthReturnTo } from "../../helpers/auth-return-to";
import { authorName, compatibilityList, safeWebURL } from "./api.mjs";
import { hasScriptFiles } from "./archive.mjs";
import { REQUIREMENT_LABELS } from "./review.mjs";

const ICONS = {
  alert: <><circle cx="12" cy="12" r="9" /><path d="M12 7.5v5.5M12 16.5h.01" /></>,
  clock: <><circle cx="12" cy="12" r="9" /><path d="M12 7v5l3 2" /></>,
  closed: <><rect x="4" y="10" width="16" height="10" rx="2" /><path d="M8 10V7a4 4 0 0 1 8 0v3" /></>,
  search: <><circle cx="11" cy="11" r="7" /><path d="m20 20-3.5-3.5" /></>,
  copy: <><rect x="8" y="8" width="12" height="12" rx="2" /><path d="M16 8V5a1 1 0 0 0-1-1H5a1 1 0 0 0-1 1v10a1 1 0 0 0 1 1h3" /></>,
  check: <path d="m5 12.5 4.5 4.5L19 7.5" />,
};

export function Icon({ name, className = "skill-icon" }) {
  return (
    <svg className={className} viewBox="0 0 24 24" aria-hidden="true">
      {ICONS[name]}
    </svg>
  );
}

export function Feedback({ loading, error, empty, onRetry }) {
  if (loading)
    return (
      <div className="skill-feedback" role="status">
        <span className="skill-spinner" />
        正在加载
      </div>
    );
  if (error) {
    const icon = error.notOpen ? "closed" : error.status === 429 ? "clock" : "alert";
    return (
      <div className={`skill-feedback error ${icon}`} role="alert">
        <Icon name={icon} className="skill-feedback-icon" />
        <p>{error.message || error}</p>
        {onRetry && (
          <button className="skill-button ghost small" onClick={onRetry}>
            重试
          </button>
        )}
      </div>
    );
  }
  if (empty)
    return (
      <div className="skill-feedback">
        <Icon name="search" className="skill-feedback-icon" />
        <h2>{empty.title}</h2>
        <p>{empty.copy}</p>
      </div>
    );
  return null;
}

export function LoginGate({ children }) {
  const location = useLocation();
  const remember = () =>
    saveAuthReturnTo(sessionStorage, location.pathname + location.search);
  return (
    <section className="skill-login">
      <h1>登录后继续</h1>
      <p>{children || "使用 BeefTV 账号管理你的技能和投稿。"}</p>
      <Link
        to="/login"
        state={{ from: location }}
        onClick={remember}
        className="skill-button"
      >
        登录 BeefTV
      </Link>
    </section>
  );
}

export function IdentityError({ identity }) {
  if (!identity.error || identity.error.status === 401) return null;
  return (
    <Feedback error={identity.error} onRetry={() => window.location.reload()} />
  );
}

export function CopyButton({ value, children = "复制链接" }) {
  const [state, setState] = useState("");
  const timer = useRef(0);
  useEffect(() => () => clearTimeout(timer.current), []);
  async function copy() {
    clearTimeout(timer.current);
    try {
      await navigator.clipboard.writeText(value);
      setState("done");
      timer.current = setTimeout(() => setState(""), 2000);
    } catch {
      setState("failed");
    }
  }
  return (
    <>
      <button
        className={`skill-button ghost${state === "done" ? " is-done" : ""}`}
        onClick={copy}
      >
        <Icon name={state === "done" ? "check" : "copy"} />
        {state === "done" ? "已复制" : children}
      </button>
      <span className="skill-copy-status" role="status">
        {state === "failed" ? "复制失败，请长按或选中链接复制。" : ""}
      </span>
    </>
  );
}

export function Showcase({ items = [], title = "成果示例" }) {
  const valid = items.filter((item) =>
    safeWebURL(typeof item === "string" ? item : item.url),
  );
  if (!valid.length) return null;
  return (
    <section className="skill-section">
      <h2>{title}</h2>
      <div className="skill-showcase">
        {valid.map((item, i) => {
          const url = safeWebURL(typeof item === "string" ? item : item.url);
          return (
            <figure key={url + i}>
              {item.type === "video" ? (
                <video src={url} controls preload="none" />
              ) : (
                <img
                  src={url}
                  alt={item.caption || item.title || "技能成果示例"}
                  loading="lazy"
                  referrerPolicy="no-referrer"
                />
              )}
              {(item.caption || item.title) && (
                <figcaption>{item.caption || item.title}</figcaption>
              )}
            </figure>
          );
        })}
      </div>
    </section>
  );
}

export function FileList({ files = [] }) {
  const containsScripts = hasScriptFiles(files);
  return (
    <>
      {containsScripts && <p className="skill-scripts-label">含脚本</p>}
      <ul className="skill-files">
        {files.map((file) => (
          <li key={file.path}>
            <code>{file.path}</code>
            <span>{file.size.toLocaleString()} 字节</span>
          </li>
        ))}
      </ul>
    </>
  );
}

export function Requirements({ items = [], notes }) {
  return <>{items.length ? (
    <ul className="skill-requirements">
      {items.map((item, i) => (
        <li key={i}>
          {typeof item === "string"
            ? (REQUIREMENT_LABELS[item] || item)
            : item.label || item.description || item.name || item.type}
        </li>
      ))}
    </ul>
  ) : (
    <p className="skill-muted">作者未声明额外依赖。</p>
  )}{notes && <p className="skill-requirement-notes">{notes}</p>}</>;
}

export function PublishingAvailability({ service, onRetry }) {
  if (service.loading) return <p className="skill-muted" role="status">正在确认投稿服务状态</p>;
  if (service.error) return <Feedback error={service.error} onRetry={onRetry} />;
  if (service.data?.publishingEnabled) return null;
  return <p className="skill-notice" role="status">投稿暂未开放。你仍可浏览、下载技能和查看已有稿件。</p>;
}

export function Compatibility({ checks, onRetry }) {
  const items = compatibilityList(checks);
  return (
    <>
    <ul className="skill-compatibility">
      {items.map((item) => (
        <li key={item.target} data-status={item.loading || item.error ? "unverified" : item.status}>
          <span className="skill-compatibility-target">{item.label}</span>
          <span className="skill-compatibility-status">
            <Icon
              name={
                item.loading || item.error ? "clock" : item.status === "supported"
                  ? "check"
                  : item.status === "unsupported"
                    ? "closed"
                    : "clock"
              }
            />
            {item.loading ? "正在检查" : item.error ? "检查失败" : item.statusLabel}
          </span>
          {!item.loading && !item.error && item.reason && (
            <span className="skill-compatibility-reason">
              {item.reason}
            </span>
          )}
          {item.error && (
            <span className="skill-compatibility-reason" role="alert">{item.error.message}</span>
          )}
        </li>
      ))}
    </ul>
    {items.some((item) => item.error) && <button type="button" className="skill-button ghost small" onClick={onRetry}>重新检查</button>}
    </>
  );
}

export function ReleaseMeta({ release }) {
  return (
    <dl className="skill-facts">
      <div>
        <dt>作者</dt>
        <dd>{authorName(release.author)}</dd>
      </div>
      <div>
        <dt>版本</dt>
        <dd>{release.versionLabel}</dd>
      </div>
      <div>
        <dt>许可证</dt>
        <dd>{release.license || "未声明"}</dd>
      </div>
      <div>
        <dt>使用费用</dt>
        <dd>安装免费，生成按所选模型计费</dd>
      </div>
      {release.minClientVersion && (
        <div>
          <dt>客户端</dt>
          <dd>{release.minClientVersion} 及以上</dd>
        </div>
      )}
    </dl>
  );
}
