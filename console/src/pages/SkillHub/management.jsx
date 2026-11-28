import React, { useEffect, useState } from "react";
import { useSearchParams } from "react-router-dom";
import {
  Feedback,
  IdentityError,
  LoginGate,
} from "./common";

export function Authorization({ api, identity, service }) {
  const [params] = useSearchParams(),
    code = params.get("user_code") || "";
  const [state, setState] = useState({ loading: true }),
    [busy, setBusy] = useState(false);
  useEffect(() => {
    if (!identity.user) return;
    if (!code) {
      setState({ error: new Error("授权链接缺少代码，请让助手重新发起。") });
      return;
    }
    const abort = new AbortController();
    api(`/authorizations/${encodeURIComponent(code)}`, { signal: abort.signal })
      .then((data) => setState({ data }))
      .catch((error) => {
        if (error.name !== "AbortError") setState({ error });
      });
    return () => abort.abort();
  }, [api, code, identity.user]);
  if (identity.loading) return <Feedback loading />;
  if (identity.error && identity.error.status !== 401)
    return <IdentityError identity={identity} />;
  if (!identity.user)
    return <LoginGate>登录后，确认是否允许 AI 助手帮你投稿技能。</LoginGate>;
  const grant = state.data;
  async function approve() {
    setBusy(true);
    try {
      await api(`/authorizations/${encodeURIComponent(code)}/approve`, {
        method: "POST",
        body: {},
      });
      setState({ data: { ...grant, status: "approved" } });
    } catch (error) {
      setState({ error });
    } finally {
      setBusy(false);
    }
  }
  return (
    <section className="skill-authorization">
      <p className="skill-eyebrow">BeefTV 投稿授权</p>
      <h1>
        {grant?.status === "approved" ? "已允许投稿" : "允许助手帮你投稿？"}
      </h1>
      <Feedback {...state} />
      <p>
        {grant?.status === "approved"
          ? "回到 AI 助手继续。每份稿件仍需你确认后才会公开发布。"
          : "请确认这是你刚刚发起的请求。"}
      </p>
      {grant && (
        <>
          <dl className="skill-facts">
            <div>
              <dt>当前账号</dt>
              <dd>{identity.user.displayName || identity.user.username}</dd>
            </div>
            <div>
              <dt>助手名称</dt>
              <dd>{grant.clientName}</dd>
            </div>
            <div>
              <dt>核对代码</dt>
              <dd>
                <code>{grant.userCode}</code>
              </dd>
            </div>
            <div>
              <dt>允许的操作</dt>
              <dd>创建和修改你的稿件、查看状态、公开发布</dd>
            </div>
            <div>
              <dt>有效时间</dt>
              <dd>授权后 30 分钟</dd>
            </div>
          </dl>
          <p className="skill-muted">
            这次授权仅用于技能投稿，不允许调用模型或使用账号余额。
          </p>
          {grant.status === "pending" ? (
            <button className="skill-button" disabled={busy || !service.data?.publishingEnabled} onClick={approve}>
              {busy ? "确认中" : "允许这次投稿"}
            </button>
          ) : (
            grant.status !== "approved" && (
              <p role="status">
                请求
                {{ expired: "已过期", revoked: "已撤销" }[grant.status] ||
                  "不可用"}
                ，请让助手重新发起。
              </p>
            )
          )}
        </>
      )}
    </section>
  );
}
