// The page only reads. Text from deployments is untrusted, so it is always added as text
// and never as HTML.

const $ = (id) => document.getElementById(id);
const BUSY_PAUSE = 1000;
const QUIET_PAUSE = 4000;
const KEY = "getspin-key";

// Stages of the belt, and the recorded states that belong to each.
const STAGES = {
  deploy: [
    ["Check source", ["CHECKING_SOURCE"]],
    ["Build", ["BUILDING"]],
    ["Your approval", ["PLANNED", "APPROVED"]],
    ["Infrastructure", ["PROVISIONING"]],
    ["Upload", ["UPLOADING"]],
    ["Publish", ["AWAITING_DECISION", "PUBLISHING"]],
    ["Verify", ["VERIFYING"]],
  ],
  rollback: [
    ["Approved", ["APPROVED"]],
    ["Publish", ["PUBLISHING"]],
    ["Verify", ["VERIFYING"]],
  ],
  destroy: [
    ["Approved", ["APPROVED"]],
    ["Delete resources", ["PROVISIONING"]],
  ],
};

const DOING = {
  CHECKING_SOURCE: (p) => `Checking the source of ${p}`,
  BUILDING: (p) => `Building ${p}`,
  PLANNED: (p) => `${p} waits for your approval`,
  APPROVED: (p) => `Starting on ${p}`,
  PROVISIONING: (p) => `Creating infrastructure for ${p}`,
  UPLOADING: (p) => `Uploading ${p}`,
  AWAITING_DECISION: (p) => `${p} waits for your decision`,
  PUBLISHING: (p) => `Publishing ${p}`,
  VERIFYING: (p) => `Verifying ${p}`,
  SUCCEEDED: (p) => `${p} is deployed`,
  AWAITING_MERGE: (p) => `${p} waits for a pull request`,
  NO_CHANGE: (p) => `${p} was already up to date`,
  CANCELLED: (p) => `The deployment of ${p} was cancelled`,
  FAILED: (p) => `The deployment of ${p} failed`,
  REVERTED: (p) => `${p} is back on its previous release`,
  NEEDS_ATTENTION: (p) => `${p} needs your attention`,
};
const OUTCOME = {
  SUCCEEDED: ["Deployed", "good"], AWAITING_MERGE: ["Waiting for a pull request", "busy"], NO_CHANGE: ["Already up to date", "good"],
  CANCELLED: ["Cancelled", ""], FAILED: ["Failed", "bad"], REVERTED: ["Restored the previous release", "bad"], NEEDS_ATTENTION: ["Needs attention", "bad"],
};
const BAD = ["FAILED", "REVERTED", "NEEDS_ATTENTION"];

const view = { project: null, deployment: null, pinned: false, after: 0, stages: [], plan: null, logStage: null, skew: 0, data: null, key: readKey() };

function readKey() {
  const given = new URLSearchParams(location.hash.slice(1)).get("key");
  if (given) {
    localStorage.setItem(KEY, given);
    // Keeps the key out of the address bar and the history.
    history.replaceState(null, "", location.pathname);
  }
  return given || localStorage.getItem(KEY);
}

function el(tag, className, text) {
  const node = document.createElement(tag);
  if (className) node.className = className;
  if (text !== undefined) node.textContent = text;
  return node;
}

// put replaces the children of a node only when they changed, so that focus and text
// selection survive a refresh.
function put(node, children) {
  const next = document.createElement(node.tagName);
  next.append(...children);
  if (next.innerHTML !== node.innerHTML) node.replaceChildren(...next.childNodes);
}

const now = () => Date.now() + view.skew;
const ms = (time) => new Date(time).getTime();
const short = (sha) => (sha || "").slice(0, 7);

function duration(length) {
  const seconds = Math.max(0, Math.floor(length / 1000));
  if (seconds < 60) return `${seconds} s`;
  if (seconds < 3600) return `${Math.floor(seconds / 60)} min ${seconds % 60} s`;
  return `${Math.floor(seconds / 3600)} h ${Math.floor((seconds % 3600) / 60)} min`;
}
function moment(time) {
  const date = new Date(time);
  const today = date.toDateString() === new Date(now()).toDateString();
  const clock = date.toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" });
  return today ? `Today at ${clock}` : `${date.toLocaleDateString([], { day: "numeric", month: "short" })} at ${clock}`;
}

async function ask(path) {
  const answer = await fetch(path, { headers: { Authorization: `Bearer ${view.key}` }, signal: AbortSignal.timeout(8000) });
  const body = await answer.json();
  if (!answer.ok) throw Object.assign(new Error(body.message), { status: answer.status });
  return body;
}

function say(title, text, command = "") {
  $("board").hidden = true;
  $("message").hidden = false;
  $("message-title").textContent = title;
  $("message-text").textContent = text;
  $("message-command").textContent = command;
  document.title = "getSpin";
}

function current() {
  const project = view.data.projects.find((p) => p.id === view.project) || view.data.projects[0];
  view.project = project.id;
  const list = project.deployments;
  const chosen = view.pinned && list.find((d) => d.id === view.deployment);
  if (!chosen) view.pinned = false;
  return [project, chosen || list[0]];
}

function choose(deployment) {
  if (view.deployment === deployment) return;
  Object.assign(view, { deployment, after: 0, stages: [], plan: null, logStage: null });
  $("log").replaceChildren();
}

const planExpired = (d) => d.state === "PLANNED" && view.plan && ms(view.plan.expiresAt) < now();
const isRunning = (d) => !d.finished && !d.interrupted && !planExpired(d);
const endOf = (d) => (isRunning(d) ? now() : ms(d.updatedAt));

function drawBelt(d) {
  const stages = STAGES[d.operation];
  const entries = view.stages;
  const lastWork = entries.findLastIndex((s) => stages.some(([, states]) => states.includes(s.state)));
  const reached = lastWork < 0 ? -1 : stages.findIndex(([, states]) => states.includes(entries[lastWork].state));
  const items = stages.map(([name, states], i) => {
    const first = entries.findIndex((s) => states.includes(s.state));
    let kind = "", time = "";
    if (first < 0) {
      if (i < reached || ["SUCCEEDED", "NO_CHANGE"].includes(d.state)) [kind, time] = ["skipped", "Not needed"];
    } else {
      const next = entries.slice(first).find((s) => !states.includes(s.state));
      time = duration((next ? ms(next.enteredAt) : endOf(d)) - ms(entries[first].enteredAt));
      kind = "done";
      if (i === reached) {
        if (BAD.includes(d.state) || d.interrupted) kind = "failed";
        else if (d.state === "CANCELLED" || planExpired(d)) [kind, time] = ["", "Stopped here"];
        else if (["PLANNED", "AWAITING_DECISION"].includes(d.state)) kind = "waiting";
        else if (!d.finished) kind = "active";
      }
    }
    const item = el("li", kind);
    const line = el("span", "time");
    if (kind === "active") line.append(el("span", "drum"));
    line.append(el("span", "", time));
    if (kind === "active" || kind === "waiting") item.setAttribute("aria-current", "step");
    item.append(el("span", "name", name), line);
    return item;
  });
  // Update in place, so that colours change smoothly and the drum keeps turning.
  const belt = $("belt");
  if (belt.children.length !== items.length) return belt.replaceChildren(...items);
  items.forEach((item, i) => {
    const old = belt.children[i];
    if (old.className !== item.className || old.firstChild.textContent !== item.firstChild.textContent) {
      old.className = item.className;
      old.toggleAttribute("aria-current", item.hasAttribute("aria-current"));
      old.replaceChildren(...item.childNodes);
    } else if (old.lastChild.lastChild.textContent !== item.lastChild.lastChild.textContent) {
      old.lastChild.lastChild.textContent = item.lastChild.lastChild.textContent;
    }
  });
}

function drawNotice(d) {
  let title = "", text = "", bad = true;
  if (d.failure) {
    title = d.failure.error.message;
    text = d.failure.error.nextStep || "";
  } else if (d.interrupted) {
    title = "getSpin stopped before this deployment finished.";
    text = "Run getspin status in the project to see what is live, then deploy again.";
  } else if (planExpired(d)) {
    [title, text, bad] = ["This plan was not approved in time.", "Run getspin deploy again to make a new one.", false];
  } else if (d.state === "PLANNED") {
    [title, text, bad] = ["The plan is ready.", "Review and approve it where you started the deployment: in the terminal or in Claude. This page cannot approve anything.", false];
  } else if (d.state === "AWAITING_DECISION") {
    [title, text, bad] = ["The branch has newer commits than this build.", "Decide in the terminal or in Claude whether to publish this build or start again.", false];
  } else if (d.state === "AWAITING_MERGE" && d.pullRequestUrl) {
    [title, text, bad] = ["Merge the pull request to continue.", d.pullRequestUrl, false];
  }
  $("notice").hidden = !title;
  $("notice").className = bad ? "notice bad" : "notice";
  if ($("notice-title").textContent !== title) $("notice-title").textContent = title;
  if ($("notice-text").textContent !== text) $("notice-text").textContent = text;
}

function drawSide(project, d) {
  const rows = [
    ["Commit", short(d.commitSha) + (view.plan?.subject ? ` ${view.plan.subject}` : "")], ["Branch", d.branch], ["Repository", d.repository],
    ["AWS account", project.accountId], ["Region", project.region], ["Build", view.plan && `${view.plan.fileCount} files, ${view.plan.totalSize}`],
    ["Approved", { terminal: "In the terminal", client_elicitation: "In Claude", cli_flag: "With a flag" }[d.approvalMethod] || d.approvalMethod],
    ["Release", d.releaseId], ["Deployment", d.id],
  ];
  put($("details"), rows.filter(([, value]) => value).flatMap(([name, value]) => [el("dt", "", name), el("dd", "", value)]));

  const changes = [...(view.plan?.resources || []).map((r) => [r.address, r.action]), ...(view.plan?.warnings || []).map((w) => [w, "warning"])];
  $("changes-section").hidden = !changes.length;
  put($("changes"), changes.map(([name, action]) => {
    const item = el("li", "", name);
    item.append(el("small", "", action));
    return item;
  }));

  put($("releases"), project.releases.length ? project.releases.slice(0, 5).map((r) => {
    const item = el("li", "", `${short(r.commitSha)} on ${r.branch}`);
    if (r.live) item.append(el("span", "live", "Live"));
    item.append(el("small", "", moment(r.publishedAt) + (r.rolledBack ? ", rolled back" : "")));
    return item;
  }) : [el("li", "", "Nothing is live yet.")]);
}

function drawHistory(project, d) {
  put($("history"), project.deployments.map((item) => {
    const row = el("tr");
    if (item.id === d.id) row.setAttribute("aria-current", "true");
    const open = el("button", "", { deploy: "Deploy", rollback: "Roll back", destroy: "Delete resources" }[item.operation] + ` ${item.id.slice(4, 12)}`);
    open.type = "button";
    open.dataset.id = item.id;
    const first = el("td");
    first.append(open);
    const [text, mark] = OUTCOME[item.state] || (item.interrupted ? ["Interrupted", "bad"] : item.state === "PLANNED" ? ["Not approved yet", "busy"] : ["Running", "busy"]);
    const outcome = el("td");
    outcome.append(el("span", `mark ${mark}`), text);
    row.append(first, outcome, el("td", "", `${short(item.commitSha)} on ${item.branch}`), el("td", "", moment(item.startedAt)),
      el("td", "", item.finished ? duration(ms(item.updatedAt) - ms(item.startedAt)) : ""));
    return row;
  }));
}

function addLines(lines) {
  const log = $("log");
  const atEnd = log.scrollHeight - log.scrollTop - log.clientHeight < 40;
  if (lines.length) log.querySelector(".none")?.remove();
  for (const line of lines) {
    const operation = STAGES[current()[1].operation];
    const name = operation.find(([, states]) => states.includes(line.stage))?.[0] || "Result";
    if (name !== view.logStage) log.append(el("h3", "", name));
    view.logStage = name;
    const row = el("p");
    row.append(el("time", "", new Date(line.at).toLocaleTimeString([], { hour12: false })), el("span", "", line.text));
    log.append(row);
    view.after = line.seq;
  }
  if (!log.childElementCount) {
    const none = el("p", "none", "No lines yet.");
    log.append(none);
  }
  if (atEnd) log.scrollTop = log.scrollHeight;
  showFollow();
}
function showFollow() {
  const log = $("log");
  $("follow").hidden = log.scrollHeight - log.scrollTop - log.clientHeight < 40;
}

function tick() {
  if (!view.data?.projects.length || $("board").hidden) return;
  const [, d] = current();
  if (!d || d.id !== view.deployment) return;
  $("elapsed").textContent = duration(endOf(d) - ms(d.startedAt));
  drawBelt(d);
}

function draw() {
  const [project, d] = current();
  $("message").hidden = true;
  $("board").hidden = false;
  $("simulation").hidden = !project.simulated;
  let title = (DOING[d.state] || (() => d.state))(project.name);
  if (d.operation === "rollback" && d.state === "SUCCEEDED") title = `${project.name} is rolled back`;
  if (d.operation === "destroy") title = { SUCCEEDED: `The resources of ${project.name} are deleted`, FAILED: `Deleting the resources of ${project.name} failed`, PROVISIONING: `Deleting the resources of ${project.name}` }[d.state] || title;
  if (d.interrupted) title = `The deployment of ${project.name} was interrupted`;
  if (planExpired(d)) title = `The plan for ${project.name} expired`;
  if ($("headline").textContent !== title) $("headline").textContent = title;
  document.title = `${title} | getSpin`;
  $("facts").textContent = `Commit ${short(d.commitSha)} on ${d.branch}, started ${moment(d.startedAt).toLowerCase()}`;
  $("latest").hidden = d.id === project.deployments[0].id;
  drawNotice(d);
  drawSide(project, d);
  drawHistory(project, d);
  tick();
}

function drawPicker() {
  $("picker").hidden = view.data.projects.length < 2;
  put($("project"), view.data.projects.map((p) => {
    const option = el("option", "", `${p.name} in ${p.accountId}${p.simulated ? " (simulation)" : ""}`);
    option.value = p.id;
    return option;
  }));
  if (view.project) $("project").value = view.project;
}

// refresh loads what changed, and returns how long to wait before the next time.
async function refresh() {
  view.data = await ask("/api/overview");
  view.skew = ms(view.data.now) - Date.now();
  $("connection").textContent = "Connected";
  if (!view.data.projects.length) {
    drawPicker();
    say("No deployments yet", "Deployments show up here by themselves. To start one, run this in your project:", "getspin deploy");
    return QUIET_PAUSE;
  }
  // Follow whatever is running, unless the developer chose something else.
  const running = view.data.projects.find((p) => p.deployments[0] && !p.deployments[0].finished && !p.deployments[0].interrupted);
  if (!view.chosenProject && running) view.project = running.id;
  const [project, d] = current();
  drawPicker();
  if (project.problem || !d) {
    say(project.problem ? `The records of ${project.name} cannot be shown` : `${project.name} has no deployments yet`, project.problem || "To start one, run this in your project:", project.problem ? "" : "getspin deploy");
    return QUIET_PAUSE;
  }
  choose(d.id);
  for (;;) {
    const query = new URLSearchParams({ project: project.id, id: d.id, after: view.after });
    const more = await ask(`/api/deployment?${query}`);
    // The developer may have picked another deployment in the meantime.
    if (view.deployment !== d.id) return 0;
    view.stages = more.stages;
    view.plan = more.plan || null;
    addLines(more.logs);
    if (more.logs.length < 500) break;
  }
  draw();
  return running ? BUSY_PAUSE : QUIET_PAUSE;
}

let timer, active = false, again = false;
async function loop() {
  clearTimeout(timer);
  if (active) {
    again = true;
    return;
  }
  active = true;
  let pause = QUIET_PAUSE;
  try {
    pause = await refresh();
  } catch (error) {
    if (error.status === 401) {
      active = false;
      $("connection").textContent = "";
      say("This page needs its private link", "Your deployments are only for you, so the plain address is not enough. Run this to open the page:", "getspin dashboard");
      return;
    }
    if (error.status) $("connection").textContent = error.message;
    else if (view.data) $("connection").textContent = "The dashboard is stopped. Run getspin dashboard to start it again.";
    else say("The dashboard is stopped", "Run this to start it again:", "getspin dashboard");
  }
  active = false;
  if (again) pause = 0;
  again = false;
  timer = setTimeout(loop, pause);
}

$("project").addEventListener("change", (event) => {
  Object.assign(view, { project: event.target.value, chosenProject: true, pinned: false });
  loop();
});
$("history").addEventListener("click", (event) => {
  const id = event.target.closest("button")?.dataset.id;
  if (!id) return;
  Object.assign(view, { pinned: true, chosenProject: true });
  choose(id);
  window.scrollTo({ top: 0 });
  loop();
});
$("latest").addEventListener("click", () => {
  view.pinned = false;
  loop();
});
$("follow").addEventListener("click", () => { $("log").scrollTop = $("log").scrollHeight; });
$("log").addEventListener("scroll", showFollow);
document.addEventListener("visibilitychange", () => { if (!document.hidden) loop(); });
window.addEventListener("hashchange", () => { view.key = readKey(); loop(); });
setInterval(tick, 1000);
loop();
