import { useRef, useState } from "react";
import { Settings, Trash2, X, Plus, RefreshCw } from "lucide-react";
export type Account = {
  ID: string;
  Name: string;
  Endpoint: string;
  Models: string[];
  Protocol: string;
};
export type Profile = {
  agent: string;
  model: string;
  account: string;
  effort: string;
  reviewer: string;
  reviewAccount: string;
  reviewModel: string;
  reviewEffort: string;
  reworks: number;
};
export function Accounts({
  accounts,
  refresh,
  request,
  agents,
}: {
  accounts: Account[];
  refresh: (a: Account[]) => void;
  request: (path: string, data?: object) => Promise<any>;
  agents: Record<string, string>;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  const [tab, select] = useState("Agent");
  const [status, setStatus] = useState<Record<string, string>>({});
  const [error, fail] = useState("");
  const [protocol, setProtocol] = useState("responses");
  const [busy, wait] = useState(false);
  const local = location.protocol === "http:";
  async function load(data?: object) {
    wait(true);
    fail("");
    try {
      const result = await request("accounts", data);
      refresh(result.accounts);
      if (!data) setStatus(await request("detect"));
      return true;
    } catch (e) {
      fail(String(e));
      return false;
    } finally {
      wait(false);
    }
  }
  return (
    <>
      <button
        title="模型与账号"
        onClick={() => {
          ref.current?.showModal();
          load();
        }}
      >
        <Settings size={18} />
      </button>
      <dialog className="accounts" ref={ref}>
        <header>
          <strong>模型与账号</strong>
          <button disabled={busy} title="重新检测" onClick={() => load()}>
            <RefreshCw size={17} />
          </button>
          <button title="关闭" onClick={() => ref.current?.close()}>
            <X />
          </button>
        </header>
        <div className="tabs">
          {["Agent", "供应商", "账号"].map((t) => (
            <button key={t} aria-pressed={t === tab} onClick={() => select(t)}>
              {t}
            </button>
          ))}
        </div>
        {tab === "Agent" &&
          Object.entries(status).map(([id, state]) => (
            <div className="provider" key={id}>
              {agents[id] || id}
              <small>{state}</small>
            </div>
          ))}
        {tab === "供应商" && (
          <>
            {[
              "Responses · Codex",
              "Messages · Claude Code",
              "Chat Completions · 直接评审",
            ].map((name, i) => (
              <div key={name}>
                <h3>{name}</h3>
                {[
                  ...new Set(
                    accounts
                      .filter(
                        (a) =>
                          a.Protocol === ["responses", "messages", "chat"][i],
                      )
                      .map((a) => a.Endpoint),
                  ),
                ].map((host) => (
                  <p key={host}>{host}</p>
                ))}
                <small>本机配置 + 自定义 HTTPS</small>
              </div>
            ))}
          </>
        )}
        {tab === "账号" && (
          <>
            {accounts.map((a) => (
              <div className="provider" key={a.ID}>
                <span>
                  {a.Name}
                  <small>
                    {a.Endpoint} · {a.Models.join(", ")}
                  </small>
                </span>
                {local && (
                  <button
                    title="移除账号"
                    disabled={busy}
                    onClick={() =>
                      confirm("移除 " + a.Name + " 的本机密钥？") &&
                      load({ remove: a.ID })
                    }
                  >
                    <Trash2 size={16} />
                  </button>
                )}
              </div>
            ))}
            {local ? (
              <form
                onSubmit={async (e) => {
                  e.preventDefault();
                  const form = e.currentTarget;
                  const data = new FormData(form);
                  if (
                    await load({
                      add: {
                        Name: String(data.get("name")).trim(),
                        Protocol: ["glm", "deepseek"].includes(protocol)
                          ? "chat"
                          : protocol,
                        Endpoint: data.get("endpoint"),
                        Models: String(data.get("models"))
                          .trim()
                          .split(/[,，\s]+/),
                      },
                      key: data.get("token"),
                    })
                  )
                    form.reset();
                }}
              >
                <h3>添加 API 账号</h3>
                <input
                  key={"name" + protocol}
                  name="name"
                  defaultValue={
                    protocol === "glm"
                      ? "智谱"
                      : protocol === "deepseek"
                        ? "DeepSeek"
                        : ""
                  }
                  required
                  placeholder="账号名称"
                />
                <select
                  value={protocol}
                  onChange={(e) => setProtocol(e.target.value)}
                >
                  <option value="responses">Codex · Responses</option>
                  <option value="messages">Claude Code · Messages</option>
                  <option value="glm">智谱 GLM-5.3 · 直接评审</option>
                  <option value="deepseek">
                    DeepSeek V4.1 Flash · 直接评审
                  </option>
                </select>
                <input
                  key={protocol}
                  name="endpoint"
                  type="url"
                  required
                  placeholder="HTTPS 服务地址"
                  defaultValue={
                    protocol === "glm"
                      ? "https://open.bigmodel.cn/api/paas/v4"
                      : protocol === "deepseek"
                        ? "https://api.deepseek.com"
                        : protocol === "responses"
                          ? "https://api.openai.com/v1"
                          : "https://api.anthropic.com"
                  }
                />
                <input
                  name="models"
                  key={"models" + protocol}
                  defaultValue={
                    protocol === "glm"
                      ? "glm-5.3"
                      : protocol === "deepseek"
                        ? "deepseek-flash"
                        : ""
                  }
                  required
                  placeholder="模型 ID，多个用逗号分隔"
                />
                <input
                  name="token"
                  type="password"
                  required
                  autoComplete="off"
                  placeholder="API Key"
                />
                <button disabled={busy}>
                  <Plus size={18} />
                  保存账号
                </button>
              </form>
            ) : (
              <p>API 账号由电脑端管理</p>
            )}
          </>
        )}
        {busy && <p>正在读取…</p>}
        {error && <p role="alert">{error}</p>}
      </dialog>
    </>
  );
}
export function Options({
  title,
  agent,
  accounts,
  id,
  effort,
  onChange,
  setEffort,
}: {
  title: string;
  agent: string;
  accounts: Account[];
  id: string;
  effort: string;
  onChange: (value: string) => void;
  setEffort: (v: string) => void;
}) {
  const list = accounts.filter(
    (a) => a.Protocol === (agent === "claude" ? "messages" : "responses"),
  );
  return (
    <>
      <select
        aria-label={title + "账号"}
        value={id}
        onChange={(e) => onChange(e.target.value)}
      >
        <option value="">{title} · 本机登录</option>
        {list.map((a) => (
          <option key={a.ID} value={a.ID}>
            {title} · {a.Name} (API)
          </option>
        ))}
        {id && !list.some((a) => a.ID === id) && (
          <option value={id}>账号已失效</option>
        )}
      </select>
      <select
        aria-label={title + "推理档位"}
        value={effort}
        onChange={(e) => setEffort(e.target.value)}
      >
        <option value="">默认推理</option>
        <option value="low">低</option>
        <option value="medium">中</option>
        <option value="high">高</option>
      </select>
    </>
  );
}
