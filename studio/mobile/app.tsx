import { useEffect, useRef, useState } from "react";
import { createRoot } from "react-dom/client";
import {
  Layers,
  MessageSquare,
  Inbox,
  Folder,
  Search,
  Plus,
  ChevronRight,
  Terminal,
  LogOut,
  RefreshCw,
} from "lucide-react";
import {
  api,
  ApiError,
  type User,
  type WorkbenchTask,
  type Waiting,
} from "../../web/src/api";
import { taskListStatus } from "../../web/src/tasks";
import { chatView, clearChats, watchChats } from "../../web/src/chat";
import "../../web/src/style.css";
import "./mobile.css";

const gateway = location.protocol + "//" + location.hostname + ":8080/#";
const tabs = [
  ["对话", MessageSquare],
  ["待办", Inbox],
  ["项目", Folder],
] as const;

function App() {
  const [user, setUser] = useState<User | null>();
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [hash, setHash] = useState(location.hash);
  const [tab, choose] = useState(0);
  const [tasks, setTasks] = useState<WorkbenchTask[]>([]);
  const [waiting, setWaiting] = useState<Waiting[]>([]);
  const [query, search] = useState("");
  const [stamp, setStamp] = useState("");
  const [tick, refresh] = useState(0);
  const list = useRef<HTMLDivElement>(null);
  const chat = useRef<HTMLDivElement>(null);
  const id = Number(hash.match(/^#\/tasks\/(\d+)\/chat$/)?.[1]);
  function reset() {
    clearChats();
    setTasks([]);
    setWaiting([]);
    search("");
    setStamp("");
    setUser(null);
  }
  async function guard<T>(p: Promise<T>) {
    try {
      return await p;
    } catch (e) {
      if (e instanceof ApiError && e.status === 401) reset();
      throw e;
    }
  }
  useEffect(() => {
    const route = () => setHash(location.hash);
    window.addEventListener("hashchange", route);
    api
      .status()
      .then((s) => setUser(s.user ?? null))
      .catch(() => {
        setError("网关连接失败");
        setUser(null);
      });
    return () => window.removeEventListener("hashchange", route);
  }, []);
  useEffect(() => {
    if (!user) return;
    if (id && chat.current) {
      const v = chatView(id, guard);
      chat.current.replaceChildren(v.root);
      const forward = (e: MouseEvent) => {
        const href = (e.target as Element).closest("a")?.getAttribute("href");
        if (href && /^#\/(term\/|tasks\/\d+$)/.test(href)) {
          e.preventDefault();
          location.assign(gateway + href.slice(1));
        }
      };
      v.root.addEventListener("click", forward);
      return () => {
        v.dispose();
        v.root.remove();
      };
    }
    const controller = new AbortController();
    const signal = controller.signal;
    let timer = 0,
      loading = false;
    const stop = watchChats(list.current!, guard);
    async function sync() {
      if (loading || signal.aborted || document.hidden) return;
      loading = true;
      clearTimeout(timer);
      try {
        const rows = await guard(api.tasks(signal));
        if (signal.aborted) return;
        setTasks(rows);
        const alerts = await guard(api.attention(signal));
        if (signal.aborted) return;
        setWaiting(alerts || []);
        setStamp(new Date().toLocaleTimeString("zh-CN", { hour12: false }));
        setError("");
      } catch (e) {
        if (!signal.aborted) setError("同步失败，请检查网络后重试");
      } finally {
        loading = false;
        if (!signal.aborted) timer = window.setTimeout(sync, 8000);
      }
    }
    for (const name of ["online", "pageshow"])
      window.addEventListener(name, sync, { signal });
    document.addEventListener("visibilitychange", sync, { signal });
    void sync();
    return () => {
      controller.abort();
      clearTimeout(timer);
      stop();
    };
  }, [user, id, tick]);
  if (!user)
    return (
      <main className="phone login">
        <header>
          <Layers />
          AgentGate
        </header>
        {user === undefined ? (
          "正在连接网关…"
        ) : (
          <form
            onSubmit={async (e) => {
              e.preventDefault();
              const data = new FormData(e.currentTarget);
              setBusy(true);
              try {
                const result = await api.login(
                  String(data.get("user")).trim(),
                  String(data.get("password")),
                );
                setUser(result.user);
                setError("");
              } catch (e) {
                setError((e as Error).message);
              } finally {
                setBusy(false);
              }
            }}
          >
            <h1>登录工作区</h1>
            <label>
              用户名
              <input name="user" autoComplete="username" required />
            </label>
            <label>
              密码
              <input
                type="password"
                name="password"
                autoComplete="current-password"
                required
              />
            </label>
            <button disabled={busy}>{busy ? "正在登录…" : "登录"}</button>
            <p role="alert">{error}</p>
          </form>
        )}
      </main>
    );
  if (id) return <div ref={chat} />;
  const active = tasks.filter((t) => !t.archived_at);
  const todo = active.filter((t) => taskListStatus(t).group === "action");
  const rows = (tab === 1 ? todo : active).filter((t) =>
    ["#" + t.id, t.title, t.project, t.target]
      .join(" ")
      .toLowerCase()
      .includes(query.toLowerCase()),
  );
  function row(t: WorkbenchTask) {
    const state = taskListStatus(t);
    const thread = t.chat && tab !== 1;
    return (
      <a
        key={t.id}
        data-chat={thread && state.group !== "done" ? t.id : undefined}
        href={thread ? "#/tasks/" + t.id + "/chat" : gateway + "/tasks/" + t.id}
      >
        <div>
          <small>
            {t.project || "任务"} · #{t.id}
          </small>
          <strong>{t.title}</strong>
          <em className={state.group}>{state.label}</em>
        </div>
        <ChevronRight />
      </a>
    );
  }
  return (
    <main className="phone">
      <header>
        <Layers />
        AgentGate
        <span />
        <button title="刷新" onClick={() => refresh(tick + 1)}>
          <RefreshCw />
        </button>
        <button
          title="退出登录"
          onClick={async () => {
            try {
              await api.logout();
              reset();
            } catch {
              setError("退出失败，请重试");
            }
          }}
        >
          <LogOut />
        </button>
      </header>
      <section ref={list}>
        <div className="bar">
          <h1>{tabs[tab][0]}</h1>
          <small>{stamp ? "上次同步 " + stamp : "正在同步…"}</small>
          <a href={gateway + "/tasks"} title="新建任务">
            <Plus />
          </a>
        </div>
        <label className="search">
          <Search />
          <input
            type="search"
            placeholder="搜索任务、项目或分支"
            value={query}
            onChange={(e) => search(e.target.value)}
          />
        </label>
        {error && <p role="alert">{error}</p>}
        {tab === 1 &&
          waiting.map((a) => (
            <a
              key={a.host_id + ":" + a.session + ":" + a.pane}
              href={
                gateway +
                "/term/" +
                a.host_id +
                "/" +
                encodeURIComponent(a.session) +
                "?from=attention" +
                (a.task_id && a.role
                  ? "&task=" + a.task_id + "&role=" + a.role
                  : "")
              }
            >
              <Terminal />
              <div>
                {a.session}
                <em>
                  {a.kind === "permission"
                    ? "等待授权"
                    : a.kind === "auth"
                      ? "等待登录"
                      : "等待回复"}
                </em>
              </div>
              <ChevronRight />
            </a>
          ))}
        {tab === 2
          ? Array.from(new Set(rows.map((t) => t.project || "其他"))).map(
              (name) => (
                <details key={name} open>
                  <summary>{name}</summary>
                  {rows.filter((t) => (t.project || "其他") === name).map(row)}
                </details>
              ),
            )
          : rows.map(row)}
        {stamp && !rows.length && !(tab === 1 && waiting.length) && (
          <p>{query ? "没有匹配结果" : "暂无记录"}</p>
        )}
      </section>
      <nav>
        {tabs.map(([label, Icon], i) => (
          <button
            key={i}
            aria-pressed={tab === i}
            onClick={() => {
              choose(i);
              search("");
              list.current?.scrollTo(0, 0);
            }}
          >
            <Icon />
            {label}
            {i === 1 && todo.length + waiting.length > 0 && (
              <b>{todo.length + waiting.length}</b>
            )}
          </button>
        ))}
      </nav>
    </main>
  );
}
createRoot(document.getElementById("root")!).render(<App />);
