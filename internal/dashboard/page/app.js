// The page reads, and passes on the answer to a plan. Text from deployments is untrusted, so it is always added as text
// and never as HTML.

import { StageChart } from "./chart.js";
import { startGlass } from "./glass.js";

const $ = (id) => document.getElementById(id);
const BUSY_PAUSE = 1000;
const QUIET_PAUSE = 4000;
const KEY = "getspin-key";
const THEME = "getspin-theme";
const VIEW = "getspin-view";
const PROJECT = "getspin-project";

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
  SUCCEEDED: ["Deployed", "good"], AWAITING_MERGE: ["Waiting for a pull request", "wait"], NO_CHANGE: ["Already up to date", "good"],
  CANCELLED: ["Cancelled", ""], FAILED: ["Failed", "bad"], REVERTED: ["Restored the previous release", "bad"], NEEDS_ATTENTION: ["Needs attention", "bad"],
};
// The developer's time, which says nothing about how fast getSpin works.
const WAITING = ["PLANNED", "AWAITING_DECISION"];
const UNLOCK = "Run getspin unlock in the project. It checks AWS and settles this deployment, and until then nothing else can be deployed.";
const BAD = ["FAILED", "REVERTED", "NEEDS_ATTENTION"];

const view = { name: sessionStorage.getItem(VIEW), page: "message", title: "", project: sessionStorage.getItem(PROJECT), deployment: null, pinned: false, after: 0, stages: [], earlier: [], plan: null, logStage: null, following: true, skew: 0, data: null, key: readKey() };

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

const inSentence = (text) => text.replace(/^Today/, "today");

// ask reads from the dashboard, or sends it something. An answer to a plan returns only
// after the developer confirmed it, which has a limit of its own.
async function ask(path, send) {
  const options = { headers: { Authorization: `Bearer ${view.key}` } };
  if (send) Object.assign(options, { method: "POST", body: JSON.stringify(send) });
  else options.signal = AbortSignal.timeout(8000);
  const answer = await fetch(path, options);
  const body = await answer.json();
  if (!answer.ok) throw Object.assign(new Error(body.message), { status: answer.status });
  return body;
}

function say(title, text, command = "") {
  $("message-title").textContent = title;
  $("message-text").textContent = text;
  $("message-command").textContent = command;
  arrange("message", "");
}

const several = () => (view.data?.projects.length || 0) > 1;

// arrange shows the parts of the page that belong to the chosen view. page is what the
// current project has to show: its board, or only a message.
function arrange(page, title) {
  Object.assign(view, { page, title });
  const all = several() && view.name === "projects";
  $("all").hidden = !all;
  $("board").hidden = all || page !== "board";
  $("message").hidden = all || page !== "message";
  $("sections").hidden = $("board").hidden;
  $("views").hidden = page !== "board" && !several();
  $("picker").hidden = $("views").firstElementChild.hidden = !several();
  document.title = [all ? "Projects" : title, "getSpin"].filter(Boolean).join(" | ");
}

function current() {
  const { projects } = view.data;
  const project = projects.find((p) => p.id === view.project) || projects.find(isBusy) || projects[0];
  view.project = project.id;
  const list = project.deployments;
  const chosen = view.pinned && list.find((d) => d.id === view.deployment);
  if (!chosen) view.pinned = false;
  return [project, chosen || list[0]];
}

function choose(deployment) {
  if (view.deployment === deployment) return;
  Object.assign(view, { deployment, after: 0, stages: [], earlier: [], plan: null, logStage: null, following: true });
  $("log").replaceChildren();
}

const planExpired = (d) => d.state === "PLANNED" && Boolean(d.planExpiresAt) && ms(d.planExpiresAt) < now();
const isRunning = (d) => !d.finished && !d.interrupted && !planExpired(d);
const isBusy = (project) => project.deployments.length > 0 && isRunning(project.deployments[0]);
// sourceOf is empty for the deletion of resources, which has no source.
const sourceOf = (d) => (d.commitSha ? `${short(d.commitSha)} on ${d.branch}` : "");
const endOf = (d) => (isRunning(d) ? now() : ms(d.updatedAt));

// workAfter returns the working time after each stage, up to the last one that was reached.
function workAfter(operation, entries, end) {
  let total = 0;
  const times = STAGES[operation].map(([, states]) => {
    entries.forEach((entry, i) => {
      if (states.includes(entry.state) && !WAITING.includes(entry.state)) total += (entries[i + 1] ? ms(entries[i + 1].enteredAt) : end) - ms(entry.enteredAt);
    });
    return total;
  });
  const reached = STAGES[operation].findLastIndex(([, states]) => entries.some((s) => states.includes(s.state)));
  return times.slice(0, reached + 1);
}

function drawChart(d) {
  const names = STAGES[d.operation].map(([name]) => name);
  const earlier = view.earlier.map((entries) => workAfter(d.operation, entries, ms(entries.at(-1).enteredAt)));
  const usual = earlier.length ? names.map((_, i) => earlier.reduce((sum, times) => sum + (times[i] ?? times.at(-1)), 0) / earlier.length) : [];
  chart.show(names, workAfter(d.operation, view.stages, endOf(d)), usual, isRunning(d));
  $("legend").hidden = !usual.length;
}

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
    if (kind === "active" || kind === "waiting") item.setAttribute("aria-current", "step");
    item.append(el("span", "name", name), el("span", "time", time));
    return item;
  });
  // Update in place, so that lines fill smoothly and the current circle keeps turning.
  const belt = $("belt");
  if (belt.children.length !== items.length) return belt.replaceChildren(...items);
  items.forEach((item, i) => {
    const old = belt.children[i];
    if (old.className !== item.className || old.firstChild.textContent !== item.firstChild.textContent) {
      old.className = item.className;
      item.hasAttribute("aria-current") ? old.setAttribute("aria-current", "step") : old.removeAttribute("aria-current");
      old.replaceChildren(...item.childNodes);
    } else if (old.lastChild.textContent !== item.lastChild.textContent) {
      old.lastChild.textContent = item.lastChild.textContent;
    }
  });
}

function drawNotice(d) {
  let title = "", text = "", bad = true;
  if (d.failure) {
    title = d.failure.error.message;
    text = d.failure.error.nextStep || "";
    if (d.unsettled && !text.includes("unlock")) text = `${text} ${UNLOCK}`.trim();
  } else if (d.interrupted) {
    title = d.unsettled ? "getSpin stopped while it was changing the site." : "getSpin stopped before it changed the site.";
    text = d.unsettled ? UNLOCK : "Run getspin deploy again.";
  } else if (planExpired(d)) {
    [title, text, bad] = ["This plan was not approved in time.", "Run getspin deploy again to make a new one.", false];
  } else if (d.state === "PLANNED") {
    [title, text, bad] = ["The plan is ready.", "", false];
    text = d.choices?.approve ? "Review it here, or answer where you started the deployment."
      : d.choices?.waiting ? "Approve it where you started the deployment: in the terminal or in Claude. This computer cannot confirm here that it is you."
      : `getSpin does not wait for the answer any more. To approve it, run getspin deploy --plan ${view.plan?.id || "<plan>"} in the project.`;
  } else if (d.state === "AWAITING_DECISION") {
    [title, text, bad] = ["The branch has newer commits than this build.", "Decide in the terminal or in Claude whether to publish this build or start again.", false];
  } else if (d.state === "AWAITING_MERGE" && d.pullRequestUrl) {
    [title, text, bad] = ["Merge the pull request to continue.", d.pullRequestUrl, false];
  }
  $("notice").hidden = !title;
  $("open-review").hidden = !canReview(d);
  $("notice").className = bad ? "notice bad" : "notice";
  if ($("notice-title").textContent !== title) $("notice-title").textContent = title;
  if ($("notice-text").textContent !== text) $("notice-text").textContent = text;
}

const canReview = (d) => d.state === "PLANNED" && !planExpired(d) && Boolean(d.choices?.waiting && view.plan);

// review is the plan in the open window. It stays as it was when it was opened, so that
// the developer approves what they read.
let review = null;

function openReview() {
  const [project, d] = current();
  if (!canReview(d)) return;
  review = { project: project.id, deployment: d.id, planHash: view.plan.hash, busy: false };
  $("review-title").textContent = `Deploy ${project.name}?`;
  const { rows, lists } = view.plan.full;
  const facts = el("dl");
  facts.append(...rows.flatMap((r) => [el("dt", "", r.label), el("dd", "", r.value)]));
  // Warnings come first, where nobody can miss them.
  const ordered = [...lists.filter((l) => l.warning), ...lists.filter((l) => !l.warning)];
  $("review-plan").replaceChildren(facts, ...ordered.map((list) => {
    const part = el("section", list.warning ? "warning" : "");
    const title = list.title || "Please note";
    const items = el("ul");
    items.append(...(list.items.length ? list.items : ["None"]).map((item) => el("li", "", item)));
    part.append(el("h3", "", title[0].toUpperCase() + title.slice(1)), items);
    return part;
  }));
  $("review-note").textContent = project.simulated ? "Simulation. Nothing will be deployed." : "";
  $("review").showModal();
  $("review-plan").scrollTop = 0;
  drawReview();
}

// drawReview keeps the buttons true to what can still be answered.
function drawReview() {
  if (!review || !$("review").open) return;
  const d = view.data.projects.find((p) => p.id === review.project)?.deployments.find((item) => item.id === review.deployment);
  const open = d && d.state === "PLANNED" && !planExpired(d) && d.choices?.waiting;
  if (!open && !review.busy) return $("review").close();
  $("review-approve").hidden = !d?.choices?.approve && !review.busy;
  $("review-approve").disabled = review.busy;
}

async function give(decision) {
  const given = review;
  const { busy, ...plan } = given;
  if (busy && decision === "approve") return;
  given.busy = decision === "approve";
  $("review-note").textContent = given.busy ? "Confirm on this Mac that it is you." : "";
  drawReview();
  try {
    await ask("/api/answer", { ...plan, decision });
    if (review === given) $("review").close();
  } catch (error) {
    if (review === given) $("review-note").textContent = error.status ? error.message : "The dashboard did not answer. Look where you started the deployment.";
  }
  given.busy = false;
  drawReview();
  loop();
}
$("open-review").addEventListener("click", openReview);
$("review-close").addEventListener("click", () => $("review").close());
$("review").addEventListener("close", () => { review = null; });
$("review-approve").addEventListener("click", () => give("approve"));
$("review-cancel").addEventListener("click", () => give("cancel"));

function drawSide(project, d) {
  const rows = [
    ["Commit", short(d.commitSha) + (view.plan?.subject ? ` ${view.plan.subject}` : "")], ["Branch", d.branch], ["Repository", d.repository],
    ["AWS account", project.accountId], ["Region", project.region], ["Build", view.plan && `${view.plan.fileCount} files, ${view.plan.totalSize}`],
    ["Approved", { terminal: "In the terminal", client_elicitation: "In Claude", dashboard: "On the dashboard", cli_flag: "With a flag" }[d.approvalMethod] || d.approvalMethod],
    ["Release", d.releaseId], ["Deployment", d.id],
  ];
  put($("details"), rows.filter(([, value]) => value).flatMap(([name, value]) => [el("dt", "", name), el("dd", "", value)]));

  const changes = [...(view.plan?.resources || []).map((r) => [r.address, r.action]), ...(view.plan?.warnings || []).map((w) => [w, "warning"])];
  $("changes-section").hidden = !changes.length;
  put($("changes"), changes.map(([name, action]) => row({ create: "+", update: "~", replace: "↻", delete: "−", warning: "!" }[action] || "·", name, action)));

  put($("releases"), project.releases.length ? project.releases.slice(0, 5).map((r) => {
    const item = row("↑", `${short(r.commitSha)} on ${r.branch}`, moment(r.publishedAt) + (r.rolledBack ? ", rolled back" : "") + (r.retained ? "" : ", files removed"));
    if (r.live) item.append(el("span", "live", "Live"));
    return item;
  }) : [el("li", "none", "Nothing is live yet.")]);
}

// row is a line of a list: a tile with a sign, the name, and a note under it.
function row(sign, name, note) {
  const item = el("li"), text = el("p", "", name), tile = el("span", "tile", sign);
  tile.setAttribute("aria-hidden", "true");
  text.append(el("small", "", note));
  item.append(tile, text);
  return item;
}

const outcomeOf = (d) => OUTCOME[d.state] || (d.interrupted ? ["Interrupted", "bad"] : planExpired(d) ? ["Plan expired", ""] : d.state === "PLANNED" ? ["Not approved yet", "wait"] : d.state === "AWAITING_DECISION" ? ["Needs your decision", "wait"] : ["Running", "busy"]);
const titleOf = (d) => ({ deploy: "Deploy", rollback: "Roll back", destroy: "Delete resources" })[d.operation];

const resultOf = (d) => (d.operation === "deploy" ? outcomeOf(d)[0] : `${titleOf(d)}: ${outcomeOf(d)[0].toLowerCase()}`);

// standingOf says how a project is doing. The lowest rank needs the developer first.
function standingOf(project) {
  if (project.problem) return { text: "Records cannot be shown", mark: "bad", rank: 2 };
  const d = project.deployments[0];
  if (!d) return { text: "No deployments yet", mark: "", rank: 3 };
  const mark = outcomeOf(d)[1];
  const rank = d.unsettled ? 0 : { wait: 0, busy: 1, bad: 2 }[mark] ?? 3;
  return { text: resultOf(d), mark, rank };
}

// byUrgency orders projects by who needs the developer first. The start time does not change
// during a deployment, so nothing moves while two projects deploy at once.
function byUrgency(a, b) {
  const started = (p) => (p.deployments.length ? ms(p.deployments[0].startedAt) : 0);
  return standingOf(a).rank - standingOf(b).rank || started(b) - started(a);
}

const placeOf = (project) => [project.accountId, project.region].filter(Boolean).join(" in ") + (project.simulated ? ", simulation" : "");

function drawProjects() {
  const projects = view.data.projects.toSorted(byUrgency);
  const ranks = projects.map((p) => standingOf(p).rank);
  const count = (rank, one, many) => {
    const found = ranks.filter((r) => r === rank).length;
    return found ? [`${found} ${found === 1 ? one : many}`] : [];
  };
  const counts = [...count(0, "needs you", "need you"), ...count(1, "is running", "are running"), ...count(2, "did not succeed", "did not succeed")];
  $("all-facts").textContent = counts.join(", ") || "Nothing is running, and nothing needs you";
  put($("projects"), projects.map(projectCard));
  put($("switches"), projects.map(projectSwitch));

  const chosen = current()[0];
  const waiting = projects.filter((p) => p !== chosen && standingOf(p).rank === 0).length;
  const name = el("strong", `mark ${standingOf(chosen).mark}`, chosen.name);
  const parts = [el("span", "sr", "Project"), name];
  if (waiting) {
    const badge = el("span", "badge", waiting);
    badge.append(el("span", "sr", waiting === 1 ? " other project needs you" : " other projects need you"));
    parts.push(badge);
  }
  put($("picker"), parts);
}

function projectButton(project, className) {
  const button = el("button", className);
  button.type = "button";
  button.dataset.project = project.id;
  if (project.id === current()[0].id) button.setAttribute("aria-current", "true");
  const place = el("li");
  place.append(button);
  return [place, button];
}

function projectSwitch(project) {
  const [place, button] = projectButton(project, "");
  const { text, mark } = standingOf(project);
  button.append(el("strong", `mark ${mark}`, project.name), el("small", "", text), el("small", "where", placeOf(project)));
  return place;
}

function projectCard(project) {
  const { text, mark } = standingOf(project);
  const [place, card] = projectButton(project, `card project ${mark}`);
  card.append(el("strong", "", project.name), el("small", "", placeOf(project)), el("span", `mark ${mark}`, text));
  const d = project.deployments[0];
  if (isBusy(project)) {
    const stages = STAGES[d.operation];
    const at = Math.max(0, stages.findIndex(([, states]) => states.includes(d.state)));
    const steps = el("span", "steps");
    steps.append(...stages.map((_, i) => el("i", i < at ? "done" : i === at ? "at" : "")));
    card.append(steps, el("small", "", `Step ${at + 1} of ${stages.length}: ${stages[at][0]}`));
  } else {
    const why = project.problem || d?.failure?.error.message;
    if (why) card.append(el("span", "why", why));
  }
  const live = project.releases.find((r) => r.live);
  card.append(el("small", "last", live ? `Live: ${short(live.commitSha)} on ${live.branch}, ${inSentence(moment(live.publishedAt))}` : "Nothing is live yet"));
  return place;
}

function drawRecent(project, d) {
  const wanted = $("search").value.trim().toLowerCase();
  const found = project.deployments.filter((item) => `${outcomeOf(item)[0]} ${titleOf(item)} ${item.commitSha} ${item.branch} ${item.id}`.toLowerCase().includes(wanted));
  put($("recent"), found.length ? found.map((item) => {
    const mark = outcomeOf(item)[1];
    const pick = el("button", `pick ${mark}`);
    pick.type = "button";
    pick.dataset.id = item.id;
    if (item.id === d.id) pick.setAttribute("aria-current", "true");
    pick.append(el("strong", "", resultOf(item)), el("span", "", sourceOf(item)),
      el("small", "", moment(item.startedAt)), el("small", "", item.finished ? duration(ms(item.updatedAt) - ms(item.startedAt)) : ""));
    const place = el("li");
    place.append(pick);
    return place;
  }) : [el("li", "none", "No deployment matches.")]);
}

function drawHistory(project, d) {
  put($("history"), project.deployments.map((item) => {
    const row = el("tr");
    if (item.id === d.id) row.setAttribute("aria-current", "true");
    const open = el("button", "", `${titleOf(item)} ${item.id.slice(4, 12)}`);
    open.type = "button";
    open.dataset.id = item.id;
    const first = el("td");
    first.append(open);
    const [text, mark] = outcomeOf(item);
    const outcome = el("td");
    outcome.append(el("span", `mark ${mark}`, text));
    row.append(first, outcome, el("td", "", sourceOf(item)), el("td", "", moment(item.startedAt)),
      el("td", "", item.finished ? duration(ms(item.updatedAt) - ms(item.startedAt)) : ""));
    return row;
  }));
}

function addLines(lines) {
  const log = $("log");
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
  settleLog();
}

// settleLog keeps the newest line in view, unless the developer scrolled away from it.
// A hidden log cannot scroll, so this also runs when the board appears.
function settleLog() {
  const log = $("log");
  if (view.following) log.scrollTop = log.scrollHeight;
  $("follow").hidden = view.following;
}
function logScrolled() {
  const log = $("log");
  view.following = log.scrollHeight - log.scrollTop - log.clientHeight < 40;
  $("follow").hidden = view.following;
}

function tick() {
  if (!view.data?.projects.length || $("board").hidden) return;
  const [, d] = current();
  if (!d || d.id !== view.deployment) return;
  $("elapsed").textContent = duration(endOf(d) - ms(d.startedAt));
  drawBelt(d);
  drawChart(d);
}

function draw() {
  const [project, d] = current();
  $("simulation").hidden = !project.simulated;
  let title = (DOING[d.state] || (() => d.state))(project.name);
  if (d.operation === "rollback" && d.state === "SUCCEEDED") title = `${project.name} is rolled back`;
  if (d.operation === "destroy") title = { SUCCEEDED: `The resources of ${project.name} are deleted`, FAILED: `Deleting the resources of ${project.name} failed`, PROVISIONING: `Deleting the resources of ${project.name}` }[d.state] || title;
  if (d.interrupted) title = `The deployment of ${project.name} was interrupted`;
  if (planExpired(d)) title = `The plan for ${project.name} expired`;
  if ($("headline").textContent !== title) $("headline").textContent = title;
  arrange("board", title);
  $("facts").textContent = `${sourceOf(d) ? `Commit ${sourceOf(d)}, started` : "Started"} ${inSentence(moment(d.startedAt))}`;
  $("latest").hidden = d.id === project.deployments[0].id;
  drawNotice(d);
  drawReview();
  drawSide(project, d);
  drawRecent(project, d);
  drawHistory(project, d);
  tick();
  settleLog();
  markSection();
}

function connection(text, good = false) {
  $("connection").textContent = text;
  $("connection").classList.toggle("off", !good);
}

// refresh loads what changed, and returns how long to wait before the next time.
async function refresh() {
  view.data = await ask("/api/overview");
  view.skew = ms(view.data.now) - Date.now();
  connection("Connected", true);
  if (!view.data.projects.length) {
    say("No deployments yet", "Deployments show up here by themselves. To start one, run this in your project:", "getspin deploy");
    return QUIET_PAUSE;
  }
  if (!view.name || (view.name === "projects" && !several())) showView(several() ? "projects" : "overview");
  const pause = view.data.projects.some(isBusy) ? BUSY_PAUSE : QUIET_PAUSE;
  const [project, d] = current();
  drawProjects();
  if (project.problem || !d) {
    say(project.problem ? `The records of ${project.name} cannot be shown` : `${project.name} has no deployments yet`, project.problem || "To start one, run this in your project:", project.problem ? "" : "getspin deploy");
    return pause;
  }
  choose(d.id);
  for (;;) {
    const query = new URLSearchParams({ project: project.id, id: d.id, after: view.after });
    const more = await ask(`/api/deployment?${query}`);
    // The developer may have picked another deployment in the meantime.
    if (view.deployment !== d.id) return 0;
    view.stages = more.stages;
    view.earlier = more.earlier;
    view.plan = more.plan || null;
    addLines(more.logs);
    if (more.logs.length < 500) break;
  }
  draw();
  return pause;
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
      view.data = null;
      connection("");
      say("This page needs its private link", "Your deployments are only for you, so the plain address is not enough. Run this to open the page:", "getspin dashboard");
      return;
    }
    if (error.status) connection(error.message);
    else if (view.data) connection("Stopped. Run getspin dashboard");
    else say("The dashboard is stopped", "Run this to start it again:", "getspin dashboard");
  }
  active = false;
  if (again) pause = 0;
  again = false;
  timer = setTimeout(loop, pause);
}

function pickProject(event) {
  const id = event.target.closest("button")?.dataset.project;
  if (!id) return;
  Object.assign(view, { project: id, pinned: false });
  sessionStorage.setItem(PROJECT, id);
  const newest = current()[1];
  if (newest) choose(newest.id);
  $("search").value = "";
  $("switcher").hidePopover();
  if (view.name === "projects") showView("overview");
  loop();
}
$("projects").addEventListener("click", pickProject);
$("switches").addEventListener("click", pickProject);

// placeSwitcher puts the list of projects under its button.
function placeSwitcher() {
  const button = $("picker").parentElement.getBoundingClientRect();
  $("switcher").style.top = `${button.bottom + 10}px`;
  // Under the right end of the button, but never past the left side of a small screen.
  const width = document.documentElement.clientWidth;
  $("switcher").style.right = `${Math.max(16, Math.min(width - button.right, width - 16 - Math.min(368, width - 32)))}px`;
}
$("switcher").addEventListener("beforetoggle", placeSwitcher);
for (const kind of ["scroll", "resize"]) window.addEventListener(kind, () => { if ($("switcher").matches(":popover-open")) placeSwitcher(); }, { passive: true });

function pickDeployment(event) {
  const id = event.target.closest("button")?.dataset.id;
  if (!id) return;
  view.pinned = true;
  choose(id);
  if (view.name === "deployments") showView("overview");
  loop();
}
$("history").addEventListener("click", pickDeployment);
$("recent").addEventListener("click", pickDeployment);
$("search").addEventListener("input", () => drawRecent(...current()));
$("latest").addEventListener("click", () => {
  view.pinned = false;
  loop();
});
$("follow").addEventListener("click", () => {
  view.following = true;
  settleLog();
});
$("log").addEventListener("scroll", logScrolled);
document.addEventListener("visibilitychange", () => { if (!document.hidden) loop(); });
window.addEventListener("hashchange", () => { view.key = readKey(); loop(); });

// All views but the one of the projects show the same deployment, each with other parts of
// the page.
function showView(name) {
  view.name = $("board").dataset.view = name;
  sessionStorage.setItem(VIEW, name);
  arrange(view.page, view.title);
  for (const button of $("views").children) button.setAttribute("aria-pressed", button.dataset.view === name);
  placeDrop();
  window.scrollTo({ top: 0 });
  settleLog();
  markSection();
}
function placeDrop() {
  const chosen = $("views").querySelector("[aria-pressed=true]");
  if (!chosen?.offsetWidth) return;
  $("views").style.setProperty("--from", `${chosen.offsetLeft}px`);
  $("views").style.setProperty("--width", `${chosen.offsetWidth}px`);
}
$("views").addEventListener("click", (event) => {
  const name = event.target.closest("button")?.dataset.view;
  if (name) showView(name);
});
new ResizeObserver(placeDrop).observe($("views"));

const calm = matchMedia("(prefers-reduced-motion: reduce)");
let jumpedTo = "", pointing;
$("sections").addEventListener("click", (event) => {
  const name = event.target.closest("button")?.dataset.section;
  if (!name) return;
  const section = $(name);
  if (!section.offsetParent) showView("overview");
  jumpedTo = name;
  section.scrollIntoView({ behavior: calm.matches ? "auto" : "smooth" });
  section.focus({ preventScroll: true });
  markSection();
  // The section may already be in view, and then only the outline shows that the click worked.
  clearTimeout(pointing);
  document.querySelector(".pointed")?.classList.remove("pointed");
  section.classList.add("pointed");
  pointing = setTimeout(() => section.classList.remove("pointed"), 1400);
});
// The section that was asked for stays marked until the developer scrolls on, because the
// last ones cannot reach the top.
for (const kind of ["wheel", "touchmove", "keydown"]) window.addEventListener(kind, () => { jumpedTo = ""; }, { passive: true });
// markSection marks the section that was asked for, or else the one nearest to the top.
function markSection() {
  const buttons = [...$("sections").children];
  const away = (name) => (name === jumpedTo ? -1 : Math.abs($(name).getBoundingClientRect().top - 104));
  const shown = buttons.filter((b) => $(b.dataset.section).offsetParent);
  const nearest = shown.sort((a, b) => away(a.dataset.section) - away(b.dataset.section))[0];
  for (const button of buttons) button === nearest ? button.setAttribute("aria-current", "true") : button.removeAttribute("aria-current");
}
window.addEventListener("scroll", markSection, { passive: true });

const dark = matchMedia("(prefers-color-scheme: dark)");
function showTheme() {
  const chosen = localStorage.getItem(THEME);
  if (chosen) document.documentElement.dataset.theme = chosen;
  for (const button of $("themes").children) button.setAttribute("aria-pressed", button.dataset.theme === (chosen || (dark.matches ? "dark" : "light")));
}
$("themes").addEventListener("click", (event) => {
  const name = event.target.closest("button")?.dataset.theme;
  if (!name) return;
  localStorage.setItem(THEME, name);
  showTheme();
});
dark.addEventListener("change", showTheme);

const chart = new StageChart($("chart"), duration);
showTheme();
startGlass();
if (view.name) showView(view.name);
setInterval(tick, 1000);
loop();
