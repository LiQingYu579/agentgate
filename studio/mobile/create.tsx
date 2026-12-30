import { useEffect, useState, useRef } from "react";
import {
  ArrowLeft,
  ArrowUp,
  ChevronRight,
  MessageSquare,
  Users,
  Terminal,
  Square,
} from "lucide-react";
import Markdown from "react-markdown";
import { api, ApiError, type LeadOptions, type Host } from "../../web/src/api";

type Guard = <T>(promise: Promise<T>) => Promise<T>;
type Dialog = {
  id: number;
  host: number;
  project: string;
  model: string;
  messages: { role: string; text: string }[];
  draft: string;
};
const dialogs = new Map<number, Dialog>();
export function clearDialogs() {
  dialogs.clear();
}
export function RecentDialogs({ query }: { query: string }) {
  return (
    <>
      {[...dialogs.values()]
        .reverse()
        .filter(
          (d) =>
            d.messages.length &&
            d.messages[0].text.toLowerCase().includes(query.toLowerCase()),
        )
        .map((d) => (
          <a key={d.id} href={"#/ask/" + d.id}>
            <MessageSquare />
            <div>
              <small>普通对话 · {d.model}</small>
              <strong>{d.messages[0].text}</strong>
            </div>
            <ChevronRight />
          </a>
        ))}
    </>
  );
}
export function Create({ route, guard }: { route: string; guard: Guard }) {
  const menu = route === "#/new";
  const terminal = route === "#/new/terminal";
  const key = Number(route.split("/")[2]);
  const [dialog] = useState<Dialog>(
    () =>
      dialogs.get(key) ?? {
        id: Date.now(),
        project: "",
        host: 0,
        model: "",
        messages: [],
        draft: "",
      },
  );
  const [hosts, setHosts] = useState<Host[]>([]);
  const [host, pick] = useState(dialog.host);
  const [options, setOptions] = useState<LeadOptions>();
  const [sessions, setSessions] = useState<string[]>();
  const [error, fail] = useState("");
  const [draft, edit] = useState(dialog.draft);
  const [status, update] = useState("");
  const [project, choose] = useState(dialog.project);
  const [model, select] = useState(dialog.model);
  const [messages, show] = useState(dialog.messages);
  const controller = useRef<AbortController | null>(null);
  const end = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (menu) return;
    let live = true;
    guard(api.hosts())
      .then((all) => {
        if (!live) return;
        const rows = all.filter((h) => terminal || h.task_automatic);
        if (!rows.length) throw Error("没有可用的主机");
        setHosts(rows);
        pick(dialog.host || rows[0].id);
      })
      .catch((e) => {
        if (live) fail(String(e));
      });
    return () => {
      live = false;
      controller.current?.abort();
    };
  }, []);
  useEffect(() => {
    if (!host) return;
    const c = new AbortController();
    setSessions(undefined);
    if (terminal)
      guard(api.sessions(host, c.signal))
        .then((data) => {
          if (c.signal.aborted) return;
          if (!data.tmux) throw Error("主机缺少 tmux");
          setSessions(data.sessions.filter((s) => s.valid).map((s) => s.name));
        })
        .catch((e) => {
          if (!c.signal.aborted) fail(String(e));
        });
    else
      guard(api.leadOptions(host))
        .then((data) => {
          if (c.signal.aborted) return;
          setOptions(data);
          choose(dialog.project || data.projects?.[0]?.id || "");
          select(
            dialog.model ||
              data.models?.find((m) => m.isDefault)?.model ||
              data.models?.[0]?.model ||
              "",
          );
          if (!data.projects?.length || !data.models?.length)
            fail("当前主机没有可用项目或模型");
        })
        .catch((e) => {
          if (!c.signal.aborted) fail(String(e));
        });
    return () => c.abort();
  }, [host]);
  useEffect(
    () => end.current?.scrollIntoView({ block: "nearest" }),
    [messages, status],
  );
  async function ask() {
    const question = draft.trim();
    if (!question || controller.current) return;
    const c = new AbortController();
    controller.current = c;
    fail("");
    update("正在连接 Codex…");
    const turn = { role: "user", text: question };
    show([...dialog.messages, turn]);
    try {
      const response = await guard(
        fetch(
          "/api/hosts/" +
            host +
            "/ask?" +
            new URLSearchParams({ project, model }),
          {
            method: "POST",
            signal: c.signal,
            headers: { "X-Agentgate": "1", "Content-Type": "application/json" },
            body: JSON.stringify({
              question,
              history: dialog.messages.slice(-8),
            }),
          },
        ).then(async (r) => {
          if (!r.ok) throw new ApiError(r.status, await r.text());
          return r;
        }),
      );
      const reader = response
        .body!.pipeThrough(new TextDecoderStream())
        .getReader();
      let buffer = "",
        answer = "";
      while (true) {
        const part = await reader.read();
        if (part.done) throw Error("连接中断");
        const lines = (buffer + part.value).split("\n");
        buffer = lines.pop()!;
        for (const line of lines) {
          const event = JSON.parse(line);
          if (event.kind === "status") update(event.text);
          if (event.kind === "error") throw Error(event.text);
          if (event.kind === "answer") answer += event.text + "\n";
          if (event.kind === "done") {
            if (c.signal.aborted) return;
            Object.assign(dialog, {
              project,
              model,
              host,
              draft: "",
              messages: [
                ...dialog.messages,
                turn,
                { role: "assistant", text: answer },
              ],
            });
            dialogs.set(dialog.id, dialog);
            show(dialog.messages);
            edit("");
            return;
          }
        }
      }
    } catch (e) {
      show(dialog.messages);
      fail(c.signal.aborted ? "已停止" : String(e));
    } finally {
      controller.current = null;
      update("");
    }
  }
  const locked = !!status || !!messages.length;
  const sessionPath = (name: string) =>
    "#/term/" + host + "/" + encodeURIComponent(name) + "?from=terminal";
  return (
    <main className="phone create">
      <header>
        <a title="返回" href={menu || key ? "#/tasks" : "#/new"}>
          <ArrowLeft />
        </a>
        {menu ? "新建" : terminal ? "新建终端" : "普通对话"}
      </header>
      {menu ? (
        <section>
          {(
            [
              ["ask", "普通对话", "Codex · 只读问答", MessageSquare],
              ["team", "多 Agent 协作", "独立分支 · 开发与评审", Users],
              ["terminal", "新建终端", "SSH · tmux", Terminal],
            ] as const
          ).map(([path, title, hint, Icon]) => (
            <a key={path} href={"#/new/" + path}>
              <Icon />
              <div>
                <strong>{title}</strong>
                <small>{hint}</small>
              </div>
              <ChevronRight />
            </a>
          ))}
        </section>
      ) : (
        <>
          <div className="picks">
            {hosts.length > 0 && (
              <select
                aria-label="主机"
                value={host}
                disabled={locked}
                onChange={(e) => {
                  setOptions(undefined);
                  fail("");
                  pick(Number(e.target.value));
                }}
              >
                {hosts.map((h) => (
                  <option key={h.id} value={h.id}>
                    {h.name}
                  </option>
                ))}
              </select>
            )}
            {options && (
              <>
                <select
                  aria-label="项目"
                  value={project}
                  disabled={locked}
                  onChange={(e) => choose(e.target.value)}
                >
                  {options.projects?.map((p) => (
                    <option key={p.id} value={p.id}>
                      {p.name}
                    </option>
                  ))}
                </select>
                <select
                  aria-label="模型"
                  value={model}
                  disabled={!!status}
                  onChange={(e) => select(e.target.value)}
                >
                  {options.models?.map((m) => (
                    <option key={m.model} value={m.model}>
                      {m.model}
                    </option>
                  ))}
                </select>
              </>
            )}
          </div>
          {error && <p role="alert">{error}</p>}
          {terminal ? (
            <section>
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  if (!sessions) return;
                  if (sessions.includes(draft)) {
                    fail("已有同名会话，请从下方接入");
                    return;
                  }
                  location.hash = sessionPath(draft);
                }}
              >
                <input
                  aria-label="终端名称"
                  placeholder="终端名称，例如 dev-1"
                  value={draft}
                  onChange={(e) => {
                    edit(e.target.value);
                    fail("");
                  }}
                  required
                  maxLength={64}
                  pattern="[a-zA-Z0-9_\-]+"
                />
                <button disabled={!sessions}>
                  <Terminal />
                  创建终端
                </button>
              </form>
              <h2>{sessions ? "现有会话" : "正在读取会话…"}</h2>
              {sessions?.map((name) => (
                <a key={name} href={sessionPath(name)}>
                  <Terminal />
                  {name}
                </a>
              ))}
            </section>
          ) : (
            <>
              <section>
                {messages.map((m, i) => (
                  <div className={m.role} key={i}>
                    <Markdown skipHtml>{m.text}</Markdown>
                  </div>
                ))}
                <small>{status}</small>
                <div ref={end} />
              </section>
              <form
                onSubmit={(e) => {
                  e.preventDefault();
                  void ask();
                }}
              >
                <textarea
                  placeholder="询问项目或代码…"
                  aria-label="问题"
                  value={status ? "" : draft}
                  readOnly={!!status}
                  onChange={(e) => {
                    edit(e.target.value);
                    dialog.draft = e.target.value;
                  }}
                />
                {status ? (
                  <button
                    type="button"
                    title="停止"
                    onClick={() => controller.current?.abort()}
                  >
                    <Square />
                  </button>
                ) : (
                  <button
                    title="发送"
                    disabled={!options || !model || !project || !draft.trim()}
                  >
                    <ArrowUp />
                  </button>
                )}
              </form>
              <small>只读 · 对话保留在当前标签页</small>
            </>
          )}
        </>
      )}
    </main>
  );
}
