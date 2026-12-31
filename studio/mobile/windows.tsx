import { Bell, BellRing } from "lucide-react";
import { Review, type ReviewTask } from "./review";
import { Accounts, Options, type Account, type Profile } from "./accounts";
import { Save } from "lucide-react";
import {
  Pin,
  Archive,
  Ellipsis,
  ArchiveRestore,
  PinOff,
  Check,
} from "lucide-react";
import { SquarePen, Square, ImagePlus } from "lucide-react";
import {
  Folder,
  Layers,
  Users,
  Bot,
  Terminal,
  ArrowUpRight,
} from "lucide-react";
import { useEffect, useState, useRef } from "react";
import {
  FlaskConical,
  ArrowLeft,
  ArrowUp,
  RefreshCw,
  QrCode,
  Search,
  X,
  Unplug,
} from "lucide-react";
import { QRCodeSVG } from "qrcode.react";
import { CopyAction, Photos, Markdown } from "./reading";
import { ArrowDown } from "lucide-react";
import "./windows.css";

type Job = {
  approval?: string;
  chat: Conversation;
  job: string;
  answer: string;
  text: string;
  image: string;
  model: string;
};
type Preference = { name?: string; pinned?: boolean; archived?: boolean };
function keyOf(t: Thread) {
  return t.source + ":" + t.id;
}
function preferences(): Record<string, Preference> {
  try {
    return JSON.parse(localStorage.getItem("threadPreferences") || "{}") || {};
  } catch {
    return {};
  }
}
type Thread = {
  test?: boolean;
  directory?: string;
  source: string;
  id: string;
  title: string;
  updated: number;
  project: string;
};
type Conversation = Thread & {
  before: number;
  revision?: string;
  messages: { text: string; offset?: number; user?: boolean }[];
};
type Pair = { url: string; fingerprint: string };
const server = (
  import.meta as ImportMeta & { env: { VITE_STUDIO_SERVER?: string } }
).env.VITE_STUDIO_SERVER;
function isTest(t: Thread) {
  return !!t.test;
}
const local = location.protocol === "http:";
const ticket = new URLSearchParams(location.hash.slice(1)).get("pair");
if (ticket) history.replaceState(null, "", "/");
async function request(path: string, data: object = {}, key = "") {
  const response = await fetch("/bridge/" + path, {
    method: "POST",
    headers: { "X-Agentgate": "1", Authorization: "Bearer " + (key || "") },
    body: JSON.stringify(data),
  });
  if (!response.ok) throw Error(await response.text());
  return response.json();
}
export function Windows() {
  const [upgrade, setUpgrade] = useState(false);
  useEffect(() => {
    const selector = 'script[type="module"][src]';
    const current = document.querySelector(selector)?.getAttribute("src");
    async function checkVersion() {
      try {
        const response = await fetch("/", { cache: "no-store" });
        if (!response.ok) return;
        const page = new DOMParser().parseFromString(
          await response.text(),
          "text/html",
        );
        const latest = page.querySelector(selector)?.getAttribute("src");
        if (latest && current && latest !== current) setUpgrade(true);
      } catch {
        // Retry when the tab regains focus.
      }
    }
    window.addEventListener("focus", checkVersion);
    return () => window.removeEventListener("focus", checkVersion);
  }, []);
  const [source, select] = useState("");
  const [threads, setThreads] = useState<Thread[]>([]);
  const [reviewTasks, setReviewTasks] = useState<
    Array<
      ReviewTask & {
        Reviewer?: string;
        Source: string;
        Phase?: string;
        Notes?: string;
        Revision?: string;
        Started: number;
      }
    >
  >([]);
  const [reviewer, chooseReviewer] = useState("");
  const [accounts, setAccounts] = useState<Account[]>([]);
  const [account, setAccount] = useState("");
  const [reviewAccount, setReviewAccount] = useState("");
  const [effort, setEffort] = useState("");
  const [reviewEffort, setReviewEffort] = useState("");
  const [profiles, setProfiles] = useState<Record<string, Profile>>(() =>
    JSON.parse(localStorage.getItem("agProfiles") || "{}"),
  );
  function saveProfile() {
    if (!chat) return;
    const name = prompt("预设名称")?.trim();
    if (!name) return;
    const next = {
      ...profiles,
      [name]: {
        agent: chat.source,
        model,
        account,
        effort,
        reviewer,
        reviewAccount,
        reviewModel,
        reviewEffort,
        reworks,
      },
    };
    localStorage.setItem("agProfiles", JSON.stringify(next));
    setProfiles(next);
  }
  function useProfile(p: Profile) {
    if (!chat || !p) return;
    if (!chat.id) {
      open({ ...chat, source: p.agent });
      setEngine(p.agent);
    }
    setAccount(p.account);
    setModel(p.model);
    setEffort(p.effort);
    chooseReviewer(p.reviewer);
    chooseReviewModel(p.reviewModel);
    setReviewAccount(p.reviewAccount);
    setReviewEffort(p.reviewEffort);
    setReworks(p.reworks);
  }
  const [reviewModel, chooseReviewModel] = useState("");
  const [reworks, setReworks] = useState(2);
  const [reviewOptions, setReviewOptions] = useState<string[]>([]);
  useEffect(() => {
    let live = true;
    setReviewOptions([]);
    if (reviewer && reviewer !== "api")
      request("models", { source: reviewer })
        .then((list) => {
          if (live) setReviewOptions(list);
        })
        .catch(() => {
          if (live) fail("评审模型列表不可用，可用默认模型");
        });
    return () => {
      live = false;
    };
  }, [reviewer]);
  const [chat, setChat] = useState<Conversation>();
  const current = useRef<Conversation | undefined>(undefined);
  function open(next?: Conversation) {
    if (next?.id && !next.id.startsWith("pending-"))
      sessionStorage.setItem("lastThread", keyOf(next));
    else if (!next || !next.id) sessionStorage.removeItem("lastThread");
    current.current = next;
    setChat(next);
  }
  const [jobs, setJobs] = useState<Record<string, Job>>({});
  const [notices, notify] = useState<Record<string, string>>({});
  const [prefs, setPrefs] = useState(preferences);
  const [archive, showArchive] = useState(false);
  const [editing, edit] = useState<Thread>();
  const manager = useRef<HTMLDialogElement>(null);
  function title(t: Thread) {
    return prefs[keyOf(t)]?.name || t.title || "未命名对话";
  }
  async function updatePreference(t: Thread, changes: Preference) {
    try {
      const result = await request("sync", {
        key: keyOf(t),
        change: { ...prefs[keyOf(t)], ...changes },
      });
      setPrefs(result.prefs);
      manager.current?.close();
    } catch {
      fail("设置保存失败");
    }
  }
  const active = chat ? jobs[keyOf(chat)] : undefined;
  const delivery = (t: Thread) =>
    reviewTasks
      .filter((r) => r.Reviewer && r.Result === t.id && r.Source === t.source)
      .sort((a, b) => b.Started - a.Started)[0];
  const report = chat && delivery(chat);
  const phase = reviewTasks.find((r) => r.ID === active?.job)?.Phase;
  const labels: Record<string, string> = {
    acceptance: "评审通过 · 等你验收",
    blocked: "评审未确认",
    limit: "达到返工上限",
    changed: "对话已变化，已暂停",
    done: "已验收",
    returned: "已退回",
  };

  const savedImages = useRef(new Map<string, string>());
  function saveDraft() {
    if (!chat || active) return;
    const key = chat.id ? keyOf(chat) : "";
    drafts.current.set(key, draft);
    if (image) savedImages.current.set(key, image);
    else savedImages.current.delete(key);
  }

  const [pair, setPair] = useState<Pair>();
  const [query, search] = useState("");
  const [draft, write] = useState("");
  const [busy, setBusy] = useState("");
  const [error, fail] = useState("");
  const end = useRef<HTMLDivElement>(null);
  const dialog = useRef<HTMLDialogElement>(null);
  async function run(label: string, action: () => Promise<void>) {
    setBusy(label);
    fail("");
    try {
      await action();
    } catch (e) {
      fail(e instanceof Error ? e.message : "连接失败");
    } finally {
      setBusy("");
    }
  }
  const [agents, setAgents] = useState<Record<string, string>>({});
  const [project, filter] = useState("");
  const log = useRef<HTMLElement>(null);
  const drafts = useRef(new Map<string, string>());
  function cachedDraft(key: string) {
    return (
      drafts.current.get(key) ?? sessionStorage.getItem("draft:" + key) ?? ""
    );
  }
  function changeDraft(value: string) {
    write(value);
    if (!chat) return;
    const key = chat.id ? keyOf(chat) : "";
    drafts.current.set(key, value);
    if (value) sessionStorage.setItem("draft:" + key, value);
    else sessionStorage.removeItem("draft:" + key);
  }
  const [engine, setEngine] = useState("");
  const [model, setModel] = useState("");
  const [models, setModels] = useState<string[]>([]);
  const [image, setImage] = useState("");
  const locked = !!busy || !!active;

  const picker = useRef<HTMLInputElement>(null);
  const [tests, showTests] = useState(false);
  const composer = useRef<HTMLTextAreaElement>(null);
  const available = ["desktop", "cursor", "claude"];
  const directories = [
    ...new Map(
      threads
        .filter((t) => available.includes(t.source))
        .slice()
        .reverse()
        .map((t) => [t.directory || t.project, t]),
    ).values(),
  ];
  const [directory, setDirectory] = useState("");
  const target = directories.find((t) => t.id === directory) || directories[0];
  useEffect(() => {
    setModels([]);
    if (!engine) return;
    let current = true;
    request("models", { source: engine })
      .then((list) => {
        if (current) setModels(list);
      })
      .catch(() => {
        if (current) fail("模型列表加载失败，可使用默认模型");
      });
    return () => {
      current = false;
    };
  }, [engine]);
  function create() {
    saveDraft();
    const initial =
      directories.find(
        (t) => !project && t.directory && t.directory === chat?.directory,
      ) ||
      directories.find((t) => t.project === (project || chat?.project)) ||
      directories[0];
    if (!initial) return;
    setDirectory(initial.id);
    const preferred =
      source ||
      chat?.source ||
      localStorage.getItem("preferredAgent") ||
      "desktop";
    const agent = available.includes(preferred) ? preferred : "desktop";
    requestAnimationFrame(() => composer.current?.focus());
    setEngine(agent);
    setAccount("");
    setEffort("");
    setModel("");
    setImage(savedImages.current.get("") || "");
    fail("");
    write(cachedDraft(""));
    open({
      id: "",
      project: initial.project,
      source: agent,
      updated: 0,
      title: "普通对话",
      revision: "new",
      messages: [],
      before: 0,
    });
  }
  function attach(file?: File) {
    if (!file) return;
    if (
      !["image/jpeg", "image/png"].includes(file.type) ||
      file.size > 4 * 1024 * 1024
    ) {
      fail("请选择 4 MB 以内的 PNG 或 JPEG 图片");
      return;
    }
    const reader = new FileReader();
    reader.onload = () => {
      setImage(String(reader.result));
      fail("");
    };
    reader.readAsDataURL(file);
  }
  async function send() {
    if (!chat || (!draft.trim() && !image) || locked) return;
    const job = crypto.randomUUID();
    submitted.current.add(job);
    const pending = chat.id
      ? chat
      : {
          ...chat,
          id: "pending-" + job,
          title: draft.trim().slice(0, 80) || "图片对话",
          updated: Date.now() / 1000,
        };
    const key = keyOf(pending);
    const visible = () => current.current && keyOf(current.current) === key;
    const follow = () => {
      if (visible())
        requestAnimationFrame(() => {
          if (visible()) end.current?.scrollIntoView();
        });
    };
    open(pending);
    fail("");
    if (!chat.id) {
      select("");
      filter("");
      search("");
      showTests(false);
      showArchive(false);
    }
    saveDraft();
    setJobs((old) => ({
      ...old,
      [key]: { chat: pending, job, answer: "", text: draft, image, model },
    }));
    notify((old) => ({ ...old, [key]: "" }));
    follow();
    try {
      const source = chat.source;
      await request("start", {
        source,
        job,
        write: !!canEdit && editOnce,
        account,
        effort,
        reviewAccount,
        reviewEffort,
        reviewer,
        reviewModel,
        reworks,
        model,
        image,
        text: draft,
        id: chat.id || target.id,
        projectSource: chat.id ? "" : target.source,
        revision: chat.revision,
      });
      setEditOnce(false);
      const sentKey = chat.id ? key : "";
      if (cachedDraft(sentKey) === draft) {
        drafts.current.delete(sentKey);
        sessionStorage.removeItem("draft:" + sentKey);
        savedImages.current.delete(sentKey);
      }
      localStorage.setItem("preferredAgent", source);
      if (!seen.current.has(job)) accepted.current.add(job);
      sync();
    } catch (e) {
      if (visible()) {
        open(chat);
        fail(e instanceof Error ? e.message : "发送失败");
      }
      setJobs((old) => {
        const next = { ...old };
        delete next[key];
        return next;
      });
    }
  }
  type Task = {
    ID: string;
    Source: string;
    Thread: string;
    Project: string;
    Text: string;
    Answer: string;
    Result: string;
    Status: string;
    Folder: string;
    Started: number;
  };
  const submitted = useRef(new Set<string>());
  const seen = useRef(new Set<string>());
  const accepted = useRef(new Set<string>());
  const syncing = useRef(false);
  const [offline, disconnect] = useState("");
  const [away, setAway] = useState(false);
  const [writable, setWritable] = useState("");
  const [editOnce, setEditOnce] = useState(false);
  const canEdit =
    chat &&
    chat.source !== "claude" &&
    !!writable &&
    writable.toLowerCase() ===
      (chat.id ? chat.directory : target?.directory)?.toLowerCase();
  const [pushing, setPushing] = useState(false);
  const [pushKey, setPushKey] = useState("");
  useEffect(() => {
    setEditOnce(false);
  }, [chat?.id, chat?.source, directory]);
  async function toggleNotifications() {
    if (
      !("serviceWorker" in navigator) ||
      !("PushManager" in window) ||
      !("Notification" in window)
    )
      throw Error("请使用支持通知的浏览器，iPhone 请从主屏幕打开");
    if (!pushing && (await Notification.requestPermission()) !== "granted")
      throw Error("未获得通知权限");
    await navigator.serviceWorker.register("/notify.js");
    const registration = await navigator.serviceWorker.ready;
    const old = await registration.pushManager.getSubscription();
    if (pushing) {
      await request("notifications", { disable: true });
      setPushing(false);
      await old?.unsubscribe();
      return;
    }
    const key = pushKey || (await request("notifications")).key;
    const subscription =
      old ||
      (await registration.pushManager.subscribe({
        userVisibleOnly: true,
        applicationServerKey: key,
      }));
    await request("notifications", { subscription });
    setPushing(true);
  }
  const [ready, markReady] = useState(false);
  async function sync() {
    if (syncing.current) return;
    syncing.current = true;
    try {
      const data: {
        writable: string;
        tasks: Task[];
        prefs: Record<string, Preference>;
      } = await request("sync");
      disconnect("");
      setReviewTasks(data.tasks);
      setPrefs(data.prefs || {});
      setWritable(data.writable || "");
      const known = new Set(data.tasks.map((t) => t.ID));
      for (const task of data.tasks) {
        const id = task.Thread || "pending-" + task.ID;
        const key = task.Source + ":" + id;
        const visible = () => current.current && keyOf(current.current) === key;
        const pane = log.current;
        const follow =
          !pane || pane.scrollHeight - pane.scrollTop - pane.clientHeight < 100;
        if (task.Status === "running" || task.Status === "approval") {
          accepted.current.add(task.ID);
          const pending: Conversation = {
            id,
            source: task.Source,
            title: task.Text.slice(0, 80),
            project: task.Project,
            updated: task.Started,
            messages: [],
            before: 0,
          };
          const existing = visible() ? current.current! : pending;
          setJobs((old) => ({
            ...old,
            [key]: {
              chat: old[key]?.chat || existing,
              job: task.ID,
              approval: task.Status === "approval" ? task.Folder : undefined,
              answer: task.Answer,
              text: task.Text,
              image: old[key]?.image || "",
              model: "",
            },
          }));
          if (follow && visible())
            requestAnimationFrame(() => {
              if (visible()) end.current?.scrollIntoView();
            });
          continue;
        }
        if (seen.current.has(task.ID)) continue;
        if (task.Result) {
          const source = task.Source;
          const result = {
            ...(await request("read", { source, id: task.Result })),
            source,
          };
          setThreads((prev) => [
            result,
            ...prev.filter((t) => keyOf(t) !== keyOf(result)),
          ]);
          if (visible()) {
            open(result);
            if (submitted.current.has(task.ID)) {
              write("");
              setImage("");
            }
            if (follow)
              requestAnimationFrame(() => {
                if (current.current === result) end.current?.scrollIntoView();
              });
          } else notify((old) => ({ ...old, [keyOf(result)]: "新回复" }));
        } else {
          const message =
            task.Status === "stopped"
              ? "已停止"
              : task.Status === "timeout"
                ? "任务超时"
                : "生成失败，请检查对话";
          if (visible()) {
            fail(message);
            if (!task.Thread) open(undefined);
          } else if (task.Thread) notify((old) => ({ ...old, [key]: message }));
        }
        seen.current.add(task.ID);
        accepted.current.delete(task.ID);
        submitted.current.delete(task.ID);
        setJobs((old) => {
          if (old[key]?.job !== task.ID) return old;
          const next = { ...old };
          delete next[key];
          return next;
        });
      }
      for (const id of accepted.current)
        if (!known.has(id)) {
          accepted.current.delete(id);
          setJobs((old) =>
            Object.fromEntries(
              Object.entries(old).filter(([, j]) => j.job !== id),
            ),
          );
          fail("任务已不在服务中，请刷新查看历史");
        }
    } catch (e) {
      disconnect(
        e instanceof Error && e.message.includes("配对")
          ? "请重新配对"
          : "连接中断，正在重连…",
      );
    } finally {
      syncing.current = false;
    }
  }
  const running = Object.keys(jobs).length;
  useEffect(() => {
    if (!ready) return;
    const check = () => {
      if (!document.hidden) sync();
    };
    check();
    window.addEventListener("online", check);
    document.addEventListener("visibilitychange", check);
    const timer = setInterval(check, running ? 550 : 3500);
    return () => {
      clearInterval(timer);
      window.removeEventListener("online", check);
      document.removeEventListener("visibilitychange", check);
    };
  }, [ready, running]);

  async function load(savedPrefs = prefs) {
    const names: Record<string, string> = await request("sources");
    setAgents(names);
    const lists = await Promise.all(
      Object.keys(names).map(async (source) => {
        try {
          return (await request("list", { source })).map((t: Thread) => ({
            ...t,
            source,
          }));
        } catch {
          fail(names[source] + " 索引不可用");
          return [];
        }
      }),
    );
    const all: Thread[] = lists.flat().sort((a, b) => b.updated - a.updated);
    setThreads(all);
    if (chat) {
      if (chat.id && !active && current.current === chat) await read(chat);
    } else if (all.length) {
      const recent = all.filter(
        (t) => !isTest(t) && !savedPrefs[keyOf(t)]?.archived,
      );
      const last = recent.find(
        (t) => keyOf(t) === sessionStorage.getItem("lastThread"),
      );
      if (last) await read(last);
      else if (recent.length && matchMedia("(min-width:720px)").matches)
        await read(recent[0]);
    }
  }
  useEffect(() => {
    document.title = "AgentGate · 对话";
    let stopped = false,
      connecting = false,
      paired = false;
    let timer: number;
    async function connect() {
      if (stopped || connecting) return;
      connecting = true;
      setBusy("正在连接");
      fail("");
      try {
        if (!local && ticket && !paired) {
          await request("connect", {}, ticket);
          paired = true;
        }
        const initial = await request("sync", { import: preferences() });
        setPrefs(initial.prefs || {});
        localStorage.removeItem("threadPreferences");
        for (const task of initial.tasks)
          if (task.Status !== "running" && task.Status !== "approval")
            seen.current.add(task.ID);
        await load(initial.prefs || {});
        markReady(true);
        request("accounts")
          .then((r) => setAccounts(r.accounts))
          .catch(() => fail("读取账号失败"));
        stopped = true;
        if (!local)
          request("notifications")
            .then((r) => {
              setPushing(r.enabled);
              setPushKey(r.key);
            })
            .catch(() => {});
      } catch (err) {
        if (err instanceof Error && err.message.includes("配对")) {
          fail(err.message);
          stopped = true;
        } else {
          fail("连接中断，正在重连…");
          timer = window.setTimeout(connect, 3500);
        }
      } finally {
        connecting = false;
        setBusy("");
      }
    }
    connect();
    window.addEventListener("online", connect);
    return () => {
      stopped = true;
      clearTimeout(timer);
      window.removeEventListener("online", connect);
    };
  }, []);
  async function read(t: Thread) {
    const key = keyOf(t);
    const job = jobs[key];
    saveDraft();
    const result =
      job?.chat || (await request("read", { id: t.id, source: t.source }));
    notify((old) => ({ ...old, [key]: "" }));
    write(
      cachedDraft(key) ||
        (job && submitted.current.has(job.job) ? job.text : ""),
    );
    setImage(job?.image || savedImages.current.get(key) || "");
    setModel(job?.model || "");
    setAccount("");
    setEffort("");
    setEngine("");
    open({ ...t, ...result, source: t.source });
    requestAnimationFrame(() => end.current?.scrollIntoView());
  }
  const projects = [...new Set(threads.map((t) => t.project))];
  const pending = Object.values(jobs).map((j) => j.chat);
  const filtered = [...pending, ...threads.filter((t) => !jobs[keyOf(t)])]
    .filter(
      (t) =>
        (archive
          ? prefs[keyOf(t)]?.archived
          : !prefs[keyOf(t)]?.archived && tests === isTest(t)) &&
        (!source || source === t.source) &&
        (!project || project === t.project) &&
        (title(t) + " " + t.title + " " + t.project + " " + agents[t.source])
          .toLowerCase()
          .includes(query.trim().toLowerCase()),
    )
    .sort(
      (a, b) =>
        Number(!!jobs[keyOf(b)]) - Number(!!jobs[keyOf(a)]) ||
        Number(!!prefs[keyOf(b)]?.pinned) - Number(!!prefs[keyOf(a)]?.pinned),
    );
  const options = Object.entries(agents)
    .map(([key, name]) => ({
      key,
      name,
      count: threads.filter((t) => t.source === key).length,
    }))
    .sort((a, b) => b.count - a.count);
  return (
    <main className={"win " + (chat ? "opened" : "")}>
      <div className="inbox">
        <header>
          <Layers size={21} color="#128572" />
          <strong>AgentGate</strong>
          <Accounts
            accounts={accounts}
            refresh={setAccounts}
            request={request}
            agents={agents}
          />
          {!local && (
            <button
              title={pushing ? "关闭通知" : "开启通知"}
              disabled={!!busy}
              onClick={() => run("更新通知", toggleNotifications)}
            >
              {pushing ? <BellRing size={18} /> : <Bell size={18} />}
            </button>
          )}
          {local && (
            <button
              title="配对手机"
              disabled={!!busy}
              onClick={() =>
                run("生成二维码", async () => {
                  setPair(await request("pair"));
                  dialog.current?.showModal();
                })
              }
            >
              <QrCode size={18} />
            </button>
          )}
          <button
            title="刷新对话列表"
            disabled={!!busy}
            onClick={() => run("刷新中", load)}
          >
            <RefreshCw size={17} />
          </button>
        </header>
        <nav aria-label="新建">
          <button disabled={!!busy || !target} onClick={create}>
            <SquarePen size={18} />
            新建普通对话
          </button>
          {server && (
            <>
              <a href={server + "/#/new/team"} target="_blank" rel="noreferrer">
                <Users size={17} />多 Agent 协作
                <small>{new URL(server).hostname}</small>
                <ArrowUpRight size={15} />
              </a>
              <a
                href={server + "/#/new/terminal"}
                target="_blank"
                rel="noreferrer"
              >
                <Terminal size={17} />
                远程终端<small>{new URL(server).hostname}</small>
                <ArrowUpRight size={15} />
              </a>
            </>
          )}
        </nav>
        {upgrade && (
          <button
            className="upgrade"
            disabled={!!busy}
            onClick={() => {
              if (
                (draft || [...drafts.current.values()].some(Boolean)) &&
                !confirm("重新加载会清除未发送的草稿，继续吗？")
              )
                return;
              location.reload();
            }}
          >
            <RefreshCw size={16} /> 新版本可用，重新加载
          </button>
        )}
        <label>
          <Search size={17} />
          <input
            placeholder="搜索对话、项目或 Agent"
            value={query}
            onChange={(e) => search(e.target.value)}
          />
        </label>
        <div className="filters">
          <select
            aria-label="Agent"
            value={source}
            onChange={(e) => select(e.target.value)}
          >
            <option value="">全部 Agent</option>
            {options
              .filter((a) => a.count)
              .map((a) => (
                <option key={a.key} value={a.key}>
                  {a.name} ({a.count})
                </option>
              ))}
          </select>
          <select
            aria-label="项目"
            value={project}
            onChange={(e) => filter(e.target.value)}
          >
            <option value="">全部项目</option>
            {projects.map((p) => (
              <option key={p}>{p}</option>
            ))}
          </select>
        </div>
        <div className="listhead">
          <strong>
            {archive ? "已归档" : tests ? "测试对话" : "最近对话"}
          </strong>
          <button
            title="归档列表"
            aria-pressed={archive}
            onClick={() => {
              showArchive(!archive);
              showTests(false);
              search("");
              filter("");
              select("");
            }}
          >
            <Archive size={14} />
            {archive ? "返回最近" : "归档"}
          </button>
          {threads.some(isTest) && (
            <button
              aria-pressed={tests}
              onClick={() => {
                showArchive(false);
                showTests(!tests);
                select("");
                filter("");
                search("");
              }}
            >
              <FlaskConical size={14} />
              {tests ? "返回最近" : "测试记录"}
            </button>
          )}
        </div>
        <section>
          {filtered.map((t) => (
            <div className="threadRow" key={keyOf(t)}>
              <button
                className="threadLink"
                disabled={!!busy}
                aria-pressed={!!chat && keyOf(t) === keyOf(chat)}
                onClick={() => run("打开中", () => read(t))}
              >
                <span>
                  <b>
                    {prefs[keyOf(t)]?.pinned && <Pin size={13} />}
                    {title(t)}
                  </b>
                  {delivery(t)?.Status === "acceptance" && <em>等你验收</em>}
                  {(jobs[keyOf(t)] || notices[keyOf(t)]) && (
                    <em>
                      {jobs[keyOf(t)]?.approval
                        ? "等你确认"
                        : jobs[keyOf(t)]
                          ? reviewTasks.find((r) => r.ID === jobs[keyOf(t)].job)
                              ?.Phase || "正在回复…"
                          : notices[keyOf(t)]}
                    </em>
                  )}
                  <small>
                    <time>
                      {new Date(t.updated * 1000).toLocaleString("zh-CN", {
                        month: "numeric",
                        day: "numeric",
                        hour: "2-digit",
                        minute: "2-digit",
                      })}
                    </time>
                    <i className={t.source} />
                    {agents[t.source]} · {t.project}
                  </small>
                </span>
              </button>
              {!jobs[keyOf(t)] && (
                <button
                  className="more"
                  title="管理对话"
                  onClick={() => {
                    edit(t);
                    manager.current?.showModal();
                  }}
                >
                  <Ellipsis size={17} />
                </button>
              )}
            </div>
          ))}
          {!filtered.length && !busy && <p>没有匹配的对话</p>}
        </section>
      </div>
      <div className={"reader " + (chat && !chat.id && !busy ? "fresh" : "")}>
        {chat && (
          <>
            <header>
              <button
                className="back"
                title="返回"
                onClick={() => {
                  saveDraft();
                  open(undefined);
                }}
                disabled={!!busy}
              >
                <ArrowLeft />
              </button>
              <strong>
                {title(chat) || chat.project}
                <small>
                  {agents[chat.source]} · {chat.project}
                </small>
              </strong>
              {chat.id && !active && (
                <button
                  title="刷新对话"
                  disabled={!!busy}
                  onClick={() => run("刷新中", () => read(chat))}
                >
                  <RefreshCw size={17} />
                </button>
              )}
            </header>
            <section
              ref={log}
              onScroll={(e) => {
                const p = e.currentTarget;
                setAway(p.scrollHeight - p.scrollTop - p.clientHeight > 240);
              }}
            >
              {!active && !!chat.before && (
                <button
                  disabled={!!busy}
                  onClick={() =>
                    run("加载中", async () => {
                      const page = await request("read", {
                        id: chat.id,
                        source: chat.source,
                        before: chat.before,
                      });
                      const height = log.current!.scrollHeight;
                      open({
                        ...chat,
                        before: page.before,
                        messages: [...page.messages, ...chat.messages],
                      });
                      requestAnimationFrame(() => {
                        if (log.current)
                          log.current.scrollTop +=
                            log.current.scrollHeight - height;
                      });
                    })
                  }
                >
                  加载更早消息
                </button>
              )}
              {chat.messages.map((m, i) =>
                m.user ? (
                  <div className="question" key={i}>
                    {m.text}
                    {m.offset != null && (
                      <Photos
                        load={() =>
                          request("images", {
                            id: chat.id,
                            source: chat.source,
                            before: m.offset,
                          })
                        }
                      />
                    )}
                    {m.text && <CopyAction text={() => m.text} />}
                  </div>
                ) : (
                  <article key={i}>
                    <Markdown text={m.text} />
                    <CopyAction text={() => m.text} />
                  </article>
                ),
              )}
              {active && <div className="question">{active.text}</div>}
              {chat.id &&
                chat.revision &&
                !report &&
                !active &&
                ["desktop", "cursor"].includes(chat.source) &&
                chat.messages.length > 0 &&
                !chat.messages.at(-1)?.user && (
                  <Review
                    key={keyOf(chat) + chat.revision}
                    thread={chat}
                    request={request}
                    tasks={reviewTasks}
                    append={(text) => {
                      if (!draft.includes(text))
                        changeDraft([draft, text].filter(Boolean).join("\n\n"));
                      composer.current?.focus();
                    }}
                  />
                )}
              {active && <article className="live">{active.answer}</article>}
              {!active && report && (
                <div className="review">
                  <strong>
                    {agents[report.Reviewer!] || report.Reviewer} ·{" "}
                    {labels[report.Status]}
                  </strong>
                  <Markdown text={report.Notes || "请查看主会话的最新结果"} />
                  {report.Status === "acceptance" &&
                    (report.Revision === chat.revision ? (
                      <div className="tools">
                        <button
                          onClick={() =>
                            request("sync", { reject: report.ID })
                              .then(() => {
                                sync();
                                composer.current?.focus();
                              })
                              .catch(() => fail("退回失败"))
                          }
                        >
                          退回
                        </button>
                        <button
                          style={{ width: "auto" }}
                          onClick={() =>
                            request("sync", { accept: report.ID })
                              .then(sync)
                              .catch(() => fail("验收失败"))
                          }
                        >
                          <Check size={16} />
                          验收通过
                        </button>
                      </div>
                    ) : (
                      <small>已有更新，请重新评审</small>
                    ))}
                </div>
              )}
              <div ref={end} />
            </section>
          </>
        )}

        {away && chat && (
          <button
            className="latest"
            onClick={() => end.current?.scrollIntoView()}
          >
            <ArrowDown size={16} />
            回到最新
          </button>
        )}
        {offline && <aside>{offline}</aside>}
        {active?.approval && (
          <div className="approval">
            <strong>允许本次任务修改文件并运行命令？</strong>
            <code>{active.approval}</code>
            <button
              onClick={() =>
                request("sync", { stop: active.job })
                  .then(() => sync())
                  .catch(() => fail("拒绝失败"))
              }
            >
              拒绝
            </button>
            <button
              onClick={() =>
                request("sync", { approve: active.job })
                  .then(() => sync())
                  .catch(() => fail("确认失败"))
              }
            >
              允许本次
            </button>
          </div>
        )}
        {(error || busy || (active && !active.approval)) && (
          <aside role="status">{error || busy || phase || "正在回复…"}</aside>
        )}
        {chat && !active && !chat.revision && (
          <aside>仅浏览 · 此来源或当前状态暂不支持续聊</aside>
        )}
        {(chat?.revision || active) && chat && (
          <form
            className="composer"
            onSubmit={(e) => {
              e.preventDefault();
              send();
            }}
          >
            {!chat.id && (
              <div className="context">
                <label>
                  <Folder size={16} />
                  工作文件夹
                  <select
                    aria-label="工作文件夹"
                    disabled={locked}
                    value={target?.id}
                    onChange={(e) => {
                      setDirectory(e.target.value);
                      open({
                        ...chat,
                        project: directories.find(
                          (t) => t.id === e.target.value,
                        )!.project,
                      });
                    }}
                  >
                    {directories.map((t) => (
                      <option key={t.id} value={t.id}>
                        {directories.some(
                          (d) => d.id !== t.id && d.project === t.project,
                        )
                          ? t.directory || t.project
                          : t.project}
                      </option>
                    ))}
                  </select>
                </label>
                <label>
                  <Bot size={16} />
                  助手
                  <select
                    aria-label="助手"
                    disabled={locked}
                    value={chat.source}
                    onChange={(e) => {
                      setEngine(e.target.value);
                      setAccount("");
                      setEffort("");
                      setModel("");
                      open({ ...chat, source: e.target.value });
                    }}
                  >
                    {available.map((k) => (
                      <option key={k} value={k}>
                        {agents[k]}
                      </option>
                    ))}
                  </select>
                </label>
              </div>
            )}
            {image && (
              <div className="attachment">
                <img src={image} alt="待发送图片" />
                <button
                  type="button"
                  title="移除图片"
                  disabled={locked}
                  onClick={() => setImage("")}
                >
                  <X size={16} />
                </button>
              </div>
            )}
            <textarea
              ref={composer}
              onKeyDown={(e) => {
                if (
                  e.key === "Enter" &&
                  !e.shiftKey &&
                  !e.nativeEvent.isComposing &&
                  matchMedia("(pointer:fine)").matches
                ) {
                  e.preventDefault();
                  send();
                }
              }}
              rows={2}
              maxLength={12000}
              disabled={locked}
              value={draft}
              onChange={(e) => changeDraft(e.target.value)}
              placeholder={
                canEdit && editOnce
                  ? "本次可修改文件，发送后需确认"
                  : chat.id
                    ? "继续对话 · 只读模式"
                    : "想问点什么？"
              }
              onPaste={(e) => {
                const f = e.clipboardData.files[0];
                if (f) {
                  e.preventDefault();
                  attach(f);
                }
              }}
            />
            {!active && (
              <details className="profileOptions">
                <summary>
                  执行配置 ·{" "}
                  {accounts.find((a) => a.ID === account)?.Name ||
                    (account ? "账号失效" : "本机配置")}{" "}
                  · {effort || "默认推理"}
                </summary>
                <div className="autoReview">
                  <Options
                    title="主执行"
                    agent={chat.source}
                    accounts={accounts}
                    id={account}
                    effort={effort}
                    setEffort={setEffort}
                    onChange={(id) => {
                      setAccount(id);
                      setModel(
                        accounts.find((a) => a.ID === id)?.Models[0] || "",
                      );
                    }}
                  />
                  {reviewer && reviewer !== "api" && (
                    <Options
                      title="评审"
                      agent={reviewer}
                      accounts={accounts}
                      id={reviewAccount}
                      effort={reviewEffort}
                      setEffort={setReviewEffort}
                      onChange={(id) => {
                        setReviewAccount(id);
                        chooseReviewModel(
                          accounts.find((a) => a.ID === id)?.Models[0] || "",
                        );
                      }}
                    />
                  )}
                  <select
                    aria-label="应用预设"
                    value=""
                    onChange={(e) => useProfile(profiles[e.target.value])}
                  >
                    <option value="">应用预设</option>
                    {Object.entries(profiles)
                      .filter(([, p]) => !chat.id || p.agent === chat.source)
                      .map(([name]) => (
                        <option key={name}>{name}</option>
                      ))}
                  </select>
                  <button title="保存预设" type="button" onClick={saveProfile}>
                    <Save size={15} />
                    保存预设
                  </button>
                </div>
              </details>
            )}
            {!active && (
              <div className="autoReview">
                <select
                  aria-label="自动评审"
                  value={reviewer === "api" ? "api:" + reviewAccount : reviewer}
                  onChange={(e) => {
                    const account = accounts.find(
                      (a) =>
                        a.Protocol === "chat" &&
                        "api:" + a.ID === e.target.value,
                    );
                    if (account) {
                      chooseReviewer("api");
                      setReviewAccount(account.ID);
                      setReviewEffort("");
                      chooseReviewModel(account.Models[0]);
                      return;
                    }
                    chooseReviewer(e.target.value);
                    setReviewAccount("");
                    setReviewEffort("");
                    chooseReviewModel("");
                  }}
                >
                  <option value="">自动评审 · 关</option>
                  {accounts
                    .filter((a) => a.Protocol === "chat")
                    .map((a) => (
                      <option key={a.ID} value={"api:" + a.ID}>
                        {a.Name} · API 评审
                      </option>
                    ))}
                  {reviewer === "api" &&
                    !accounts.some((a) => a.ID === reviewAccount) && (
                      <option value={"api:" + reviewAccount}>
                        评审账号已失效
                      </option>
                    )}
                  {available.map((k) => (
                    <option key={k} value={k}>
                      {agents[k]} 评审
                    </option>
                  ))}
                </select>
                {reviewer && (
                  <>
                    <select
                      aria-label="评审模型"
                      value={reviewModel}
                      onChange={(e) => chooseReviewModel(e.target.value)}
                    >
                      {!reviewAccount && <option value="">默认评审模型</option>}
                      {(reviewAccount
                        ? accounts.find((a) => a.ID === reviewAccount)
                            ?.Models || []
                        : reviewOptions
                      ).map((m) => (
                        <option key={m}>{m}</option>
                      ))}
                    </select>
                    <select
                      aria-label="返工上限"
                      value={reworks}
                      onChange={(e) => setReworks(Number(e.target.value))}
                    >
                      {[0, 1, 2, 3, 4, 5].map((n) => (
                        <option key={n} value={n}>
                          {n ? "最多返工 " + n + " 次" : "仅评审"}
                        </option>
                      ))}
                    </select>
                  </>
                )}
              </div>
            )}
            <div className="tools">
              <input
                hidden
                ref={picker}
                type="file"
                accept="image/jpeg,image/png"
                onChange={(e) => {
                  attach(e.target.files?.[0]);
                  e.target.value = "";
                }}
              />
              <button
                title="添加图片"
                type="button"
                disabled={locked}
                onClick={() => picker.current?.click()}
              >
                <ImagePlus size={19} />
              </button>
              <select
                aria-label="模型"
                value={model}
                disabled={locked}
                onFocus={() => setEngine(chat.source)}
                onChange={(e) => setModel(e.target.value)}
              >
                {!account && <option value="">默认模型</option>}
                {(account
                  ? accounts.find((a) => a.ID === account)?.Models || []
                  : models
                ).map((m) => (
                  <option key={m}>{m}</option>
                ))}
              </select>
              {canEdit && !active ? (
                <button
                  className="permission"
                  type="button"
                  aria-pressed={editOnce}
                  onClick={() => setEditOnce(!editOnce)}
                >
                  {editOnce ? "本次可修改" : "只读"}
                </button>
              ) : (
                !active && <small>只读</small>
              )}
              {active ? (
                <button
                  type="button"
                  title="停止生成"
                  key="stop"
                  onClick={(event) => {
                    event.preventDefault();
                    request("sync", { stop: active.job })
                      .then(() => sync())
                      .catch(() => fail("停止失败，请检查连接"));
                  }}
                >
                  <Square size={16} fill="currentColor" />
                </button>
              ) : (
                <button
                  key="send"
                  title="发送"
                  disabled={locked || (!draft.trim() && !image)}
                >
                  <ArrowUp />
                </button>
              )}
            </div>
          </form>
        )}
      </div>
      {!chat && (busy || error) && <aside>{error || busy}</aside>}
      <dialog ref={manager} className="manage" onClose={() => edit(undefined)}>
        {editing && (
          <>
            <header>
              <strong>管理对话</strong>
              <button title="关闭" onClick={() => manager.current?.close()}>
                <X size={18} />
              </button>
            </header>
            <form
              key={keyOf(editing)}
              onSubmit={(e) => {
                e.preventDefault();
                updatePreference(editing, {
                  name: String(
                    new FormData(e.currentTarget).get("name"),
                  ).trim(),
                });
              }}
            >
              <input
                name="name"
                aria-label="对话标题"
                defaultValue={title(editing)}
                placeholder="对话标题"
              />
              <button title="保存名称">
                <Check size={18} />
                保存
              </button>
            </form>
            <button
              onClick={() =>
                updatePreference(editing, {
                  pinned: !prefs[keyOf(editing)]?.pinned,
                })
              }
            >
              {prefs[keyOf(editing)]?.pinned ? (
                <>
                  <PinOff size={17} />
                  取消置顶
                </>
              ) : (
                <>
                  <Pin size={17} />
                  置顶
                </>
              )}
            </button>
            <button
              onClick={() => updatePreference(editing, { archived: !archive })}
            >
              {archive ? (
                <>
                  <ArchiveRestore size={17} />
                  移回最近对话
                </>
              ) : (
                <>
                  <Archive size={17} />
                  归档
                </>
              )}
            </button>
          </>
        )}
      </dialog>
      <dialog ref={dialog}>
        <header>
          <strong>手机配对</strong>
          <button title="关闭" onClick={() => dialog.current?.close()}>
            <X />
          </button>
        </header>
        {pair && (
          <>
            <QRCodeSVG value={pair.url} size={192} marginSize={3} />
            <p>同一局域网扫码 · 两分钟内有效</p>
            <small>临时证书 SHA-256</small>
            <code>{pair.fingerprint || new URL(pair.url).hostname}</code>
            <button
              onClick={() =>
                run("正在断开", async () => {
                  await request("revoke");
                  dialog.current?.close();
                  setPair(undefined);
                })
              }
            >
              <Unplug size={17} />
              撤销配对
            </button>
          </>
        )}
      </dialog>
    </main>
  );
}
