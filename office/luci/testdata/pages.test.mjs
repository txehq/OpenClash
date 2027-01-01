// What the pages say when answers come late, in another order, or not at all. luci_test.go runs this;
// by hand: node testdata/pages.test.mjs
import assert from "node:assert/strict";
import { test } from "node:test";
import { held, open, refuse, sleep, until } from "./browser.mjs";

const person = (id, name, more = {}) => ({
  id, name, email: `${id}@example.com`, state: "online", slot: 1, instance: 11, vlan: 401, cidr: "10.40.1.0/24", exit_ip: "203.0.113.1", same_exit: [],
  follow: true, follow_missing: [], bound: false, wifi_password: "ready", last_op: "", created: "2027-01-01T00:00:00Z", ...more
});
const op = (id, kind, state, steps = []) => ({ id, kind, state, created: "2027-01-01T10:00:00Z", steps: steps.map(([name, state, message]) => ({ name, state, message })) });
const gone = () => { throw refuse("not_found", "there is no such operation"); };

// a daemon in memory; a test changes people and ops, or replaces a call
function office(people, ops = {}) {
  const d = {
    people, all: ops,
    engineers: () => ({ engineers: d.people }),
    engineer: id => d.people.find(e => e.id == id) || gone(),
    op: id => d.all[id] || gone(),
    ops: () => ({ ops: Object.values(d.all).filter(o => ["control_select", "control_profile", "reload_all", "company_rules"].includes(o.kind)) }),
    preflight: () => ({ ok: true, problems: [] }),
    office_access: () => ({ in_force: true }),
    control: () => ({ state: "online", exit_ip: "203.0.113.0" }),
    selections: () => ({ groups: [{ name: "Main", now: "node-1", options: ["node-1", "node-2", "node-3"] }] }),
    company_rules: () => ({ rev: 1, rules: [] })
  };
  return d;
}

/* ---- a subscription link is forgotten on leaving ---- */

for (const [view, hash, where] of [["engineers", "add", "Add engineer"], ["engineers", "eng_a", "Manage"], ["control", "", "Control"]])
  for (const way of ["pagehide", "another view"]) {
    if (view == "control" && way != "pagehide") continue; // its other views are other documents
    test(`${where}: ${way} clears the link`, async () => {
      const page = await open(view, hash, office([person("eng_a", "Mira")]));
      const link = page.input("link");
      link.value = "https://sub.example.net/tok3n";
      if (way == "pagehide") page.window.dispatchEvent(new Event("pagehide"));
      else page.location.hash = "";
      assert.equal(link.value, "");
    });
  }

test("a link that was refused stays for another try, and a new one cannot be typed meanwhile", async () => {
  const d = office([person("eng_a", "Mira")]), answer = held();
  d.subscription = async () => { await answer.promise; throw refuse("bad_request", "this is not a link"); };
  const page = await open("engineers", "eng_a", d), link = page.input("link");
  link.value = "sub.example.net";
  page.click("Check and replace");
  assert.equal(link.disabled, true);
  answer.give();
  await page.shows("this is not a link");
  assert.equal(link.value, "sub.example.net");
  assert.equal(link.disabled, false);
});

/* ---- Control ---- */

test("Control: what is said belongs to the node that was asked for", async () => {
  const d = office([person("eng_a", "Mira")]), answer = held();
  d.select = async () => { await answer.promise; d.all.op_1 = op("op_1", "control_select", "done", [["select", "done"], ["follow:eng_a", "done"]]); return { op: "op_1" }; };
  const page = await open("control", "", d);
  page.set("node Main", "node-2");
  page.click("Switch: Main");
  await until("the request", () => page.asked.some(a => a.name == "select"));
  assert.equal(page.input("node Main").disabled, true, "the choice is locked");
  page.set("node Main", "node-3"); // as if it were not
  assert.equal(page.button("Switch: Main").disabled, true, "Switch is locked");
  assert.equal(page.button("Check and use").disabled, true, "and so is the link");
  answer.give();
  await page.shows("Who got");
  await until("the lock is gone", () => !page.input("node Main").disabled);
  assert.match(page.text(), /Main → node-2/);
  assert.doesNotMatch(page.text(), /Main → node-3/);
  assert.deepEqual(page.asked.find(a => a.name == "select").body, { group: "Main", node: "node-2" });
});

test("Control: after a refusal one can choose again", async () => {
  const d = office([person("eng_a", "Mira")]);
  d.select = () => { throw refuse("busy", "another change is running"); };
  const page = await open("control", "", d);
  page.set("node Main", "node-2");
  page.click("Switch: Main");
  await page.shows("another change is running");
  await until("the lock is gone", () => !page.input("node Main").disabled && !page.button("Switch: Main").disabled);
});

const notCopied = () => ({ op_1: op("op_1", "control_select", "failed", [["select", "done"], ["follow:eng_a", "failed", "the core did not answer"]]) });

test("Control: a retry that the daemon does not know any more is not done", async () => {
  const d = office([person("eng_a", "Mira")], notCopied());
  d.follow = () => ({ op: "op_gone" });
  const page = await open("control", "", d);
  page.click("Retry: Mira");
  await until("a result", () => /Unknown|Done/.test(page.row("Mira")));
  assert.match(page.row("Mira"), /Unknown/);
});

test("Control: whoever is deleted during a retry is deleted, not done", async () => {
  const d = office([person("eng_a", "Mira"), person("eng_b", "Jonas")], notCopied());
  d.follow = () => { d.people = d.people.slice(1); return { op: "op_gone" }; };
  const page = await open("control", "", d);
  page.click("Retry: Mira");
  await until("a result", () => /Deleted|Done|Unknown/.test(page.row("Mira")));
  assert.match(page.row("Mira"), /Deleted/);
  assert.equal(page.button("Retry: Mira"), undefined);
});

test("Control: a retry for somebody who is gone already says so", async () => {
  const d = office([person("eng_a", "Mira"), person("eng_b", "Jonas")], notCopied());
  const page = await open("control", "", d);
  d.people = d.people.slice(1);
  page.click("Retry: Mira");
  await page.shows("Mira has been deleted.");
  assert.equal(page.asked.some(a => a.name == "follow"), false);
});

test("Control: a retry that is done is done", async () => {
  const d = office([person("eng_a", "Mira")], notCopied());
  d.follow = () => { d.all.op_2 = op("op_2", "follow_on", "done", [["follow_now", "done"]]); return { op: "op_2" }; };
  const page = await open("control", "", d);
  page.click("Retry: Mira");
  await until("a result", () => /Done/.test(page.row("Mira")));
});

test("Control: a part of somebody who was deleted since is not called done", async () => {
  const page = await open("control", "", office([], { op_1: op("op_1", "control_select", "done", [["select", "done"], ["follow:eng_x", "done"]]) }));
  assert.match(page.row("Deleted engineer"), /^Deleted engineerDeleted/);
});

test("Control: of two retries at once, each says what became of its own engineer", async () => {
  const d = office([person("eng_a", "Mira"), person("eng_b", "Jonas")],
    { op_1: op("op_1", "control_select", "failed", [["select", "done"], ["follow:eng_a", "failed", "x"], ["follow:eng_b", "failed", "x"]]) });
  d.follow = id => { d.all["op_" + id] = op("op_" + id, "follow_on", "running", [["follow_now", "running"]]); return { op: "op_" + id }; };
  const page = await open("control", "", d);
  page.click("Retry: Mira");
  page.click("Retry: Jonas");
  await until("both run", () => page.asked.filter(a => a.name == "op").length >= 2);
  d.people = [person("eng_a", "Mira", { follow_missing: ["Main"] }), person("eng_b", "Jonas")];
  for (const id of ["eng_a", "eng_b"]) d.all["op_" + id] = op("op_" + id, "follow_on", "done", [["follow_now", "done"]]);
  await until("Jonas is done", () => /Done/.test(page.row("Jonas")));
  await until("Mira lacks the node", () => /No such node/.test(page.row("Mira")));
});

test("Control and Reload: what was started is shown although the engineers cannot be read", async () => {
  for (const [view, name, kind, text] of [["control", "select", "control_select", "Switching."], ["reload", "reload_all", "reload_all", "It goes on when you leave"]]) {
    const d = office([person("eng_a", "Mira")]), all = d.engineers;
    d[name] = () => { d.all.op_1 = op("op_1", kind, "running", [["select", "running"]]); return { op: "op_1" }; };
    const page = await open(view, "", d);
    d.engineers = () => { throw refuse("no_answer", "no answer"); };
    if (view == "control") page.set("node Main", "node-2");
    page.click(view == "control" ? "Switch: Main" : "Reload all");
    await page.shows(text);
    d.engineers = all;
  }
});

test("Control: a failed switch does not say whose node is unchanged", async () => {
  const page = await open("control", "", office([person("eng_a", "Mira")], { op_1: op("op_1", "control_select", "failed", [["select", "failed", "no answer in time"], ["follow:eng_a", "pending"]]) }));
  assert.match(page.text(), /The switch failed\. .*no answer in time/);
  assert.doesNotMatch(page.text(), /[Nn]obody|anybody/);
});

/* ---- Reload ---- */

test("Reload: an older retry does not change a newer run", async () => {
  const d = office([person("eng_a", "Mira")], { op_1: op("op_1", "reload_all", "failed", [["reload:eng_a", "failed", "no answer"]]) });
  d.reload = () => { d.all.op_r = op("op_r", "reload", "running", [["prepare_profile", "running"]]); return { op: "op_r" }; };
  d.reload_all = () => { d.all.op_2 = { ...op("op_2", "reload_all", "failed", [["reload:eng_a", "failed", "the new run failed"]]), created: "2027-01-01T11:00:00Z" }; return { op: "op_2" }; };
  const page = await open("reload", "", d);
  page.click("Retry: Mira");
  await until("the retry runs", () => /Running/.test(page.row("Mira")));
  page.click("Reload all");
  await page.shows("the new run failed");
  d.all.op_r = op("op_r", "reload", "done", [["prepare_profile", "done"]]);
  await sleep(150);
  assert.match(page.row("Mira"), /Failed/);
  assert.match(page.text(), /0 of 1 reloaded/);
});

test("Reload: a retry whose operation is gone is unknown, and somebody deleted does not count", async () => {
  const d = office([person("eng_a", "Mira"), person("eng_b", "Jonas")],
    { op_1: op("op_1", "reload_all", "failed", [["reload:eng_a", "failed", "no answer"], ["reload:eng_b", "done"]]) });
  d.reload = () => ({ op: "op_gone" });
  const page = await open("reload", "", d);
  page.click("Retry: Mira");
  await until("a result", () => /Unknown/.test(page.row("Mira")));
  d.reload = () => { d.people = d.people.slice(1); return { op: "op_gone" }; };
  page.click("Retry: Mira");
  await page.shows("1 of 1 reloaded");
  assert.match(page.row("Deleted engineer"), /^Deleted engineerDeleted/);
});

test("Reload: somebody added since the page was opened is not called deleted", async () => {
  const d = office([person("eng_a", "Mira")]);
  const page = await open("reload", "", d);
  d.people = [...d.people, person("eng_b", "Jonas")];
  d.reload_all = () => { d.all.op_1 = op("op_1", "reload_all", "running", [["reload:eng_a", "running"], ["reload:eng_b", "pending"]]); return { op: "op_1" }; };
  page.click("Reload all");
  await page.shows("0 of 2 reloaded");
  assert.doesNotMatch(page.text(), /Deleted/);
});

/* ---- cut off only when the daemon says so ---- */

const open_ = "no answer; the network may still be open: this is repeated until it works; the Wi-Fi password may still work";

for (const [kind, state, badge, plain] of [["suspend", "suspended", "Suspension not finished", "Suspended"], ["delete", "deleting", "Deletion not finished", "Being deleted"], ["stop", "stopped", "Stop not finished", "Stopped"]])
  test(`an unfinished ${kind} claims nothing and shows what may still work`, async () => {
    const d = office([person("eng_a", "Mira", { state, last_op: "op_1" })], { op_1: op("op_1", kind, kind == "stop" ? "failed" : "blocked", [["block", "failed", open_], ["stop_instance", "pending"]]) });
    const page = await open("engineers", "eng_a", d);
    await page.shows("not finished.");
    const box = page.frame.querySelectorAll(".alert-message").map(b => b.textContent).join();
    assert.match(box, /the network may still be open/);
    assert.match(box, /the Wi-Fi password may still work/);
    assert.match(page.text(), new RegExp(badge));
    assert.doesNotMatch(page.text(), /cut off/);
    const list = await open("engineers", "", d);
    assert.match(list.row("Mira"), new RegExp(badge));
    assert.match(list.row("Mira"), /the network may still be open/);
    assert.doesNotMatch(list.row("Mira"), new RegExp(plain));
  });

test("a suspension that is done, or was done long ago, is called so", async () => {
  const d = office([person("eng_a", "Mira", { state: "suspended", last_op: "op_1" }), person("eng_b", "Jonas", { state: "suspended", last_op: "op_old" })],
    { op_1: op("op_1", "suspend", "done", [["block", "done"]]) });
  const page = await open("engineers", "", d);
  assert.match(page.row("Mira"), /Suspended/);
  assert.match(page.row("Jonas"), /Suspended/);
  d.op = () => { throw refuse("no_answer"); };
  assert.match((await open("engineers", "", d)).row("Mira"), /Suspension not confirmed/);
});

test("after a resume that failed nobody is simply called suspended", async () => {
  const d = office([person("eng_a", "Mira", { state: "suspended", last_op: "op_1" })], { op_1: op("op_1", "resume", "failed", [["open_network", "failed", "no answer"]]) });
  assert.match((await open("engineers", "", d)).row("Mira"), /Suspension not confirmed/);
  d.all.op_1 = op("op_1", "replace_wifi_password", "failed", [["replace_wifi", "failed", "no answer"]]); // it does not touch the network
  assert.match((await open("engineers", "", d)).row("Mira"), /Suspended/);
});

test("somebody who does not work is not called blocked", async () => {
  const page = await open("engineers", "eng_a", office([person("eng_a", "Mira", { state: "unhealthy", fault: "recheck failed at check_exit" })]));
  const box = page.frame.querySelectorAll(".alert-message")[0].textContent;
  assert.match(box, /Not working: Failed: Check the exit IP/);
  assert.doesNotMatch(box, /[Bb]locked/);
});

test("an unfinished setup or new link: the daemon's words, and no promise", async () => {
  for (const kind of ["create", "change_subscription"]) {
    const d = office([person("eng_a", "Mira", { last_op: "op_1" })], { op_1: op("op_1", kind, "failed", [["check_profile", "failed", "no answer; the network is blocked, because the last working profile could not be restored either"]]) });
    const page = await open("engineers", "eng_a", d);
    await page.shows("could not be restored either");
    assert.doesNotMatch(page.text(), /stay in use|has no access|Nobody else/);
  }
});

test("Company rules: nobody is said to have the previous rules back", async () => {
  const page = await open("company-rules", "", office([person("eng_a", "Mira"), person("eng_b", "Jonas")],
    { op_1: op("op_1", "company_rules", "failed", [["apply:eng_a", "done"], ["apply:eng_b", "failed", "the core refused the rules"]]) }));
  assert.match(page.row("Mira"), /Not published/);
  assert.doesNotMatch(page.text(), /Previous rules|is blocked/);
});

/* ---- two administrators, and answers in another order ---- */

test("somebody deleted elsewhere: nothing goes on running on the page", async () => {
  const d = office([person("eng_a", "Mira", { last_op: "op_1" })], { op_1: op("op_1", "reload", "running", [["prepare_profile", "running"]]) });
  const page = await open("engineers", "eng_a", d), link = page.input("link");
  link.value = "https://sub.example.net/tok3n";
  await page.shows("Reload: running.");
  d.people = [];
  delete d.all.op_1;
  await page.shows("This engineer has been deleted.");
  await sleep(50);
  assert.doesNotMatch(page.text(), /running/);
  assert.equal(page.button("Retry"), undefined);
  assert.equal(link.value, "");
});

test("the steps of a deletion stay after its end", async () => {
  const d = office([person("eng_a", "Mira", { state: "deleting", last_op: "op_1" })], { op_1: op("op_1", "delete", "running", [["block", "running"]]) });
  const page = await open("engineers", "eng_a", d);
  await page.shows("Deletion: running.");
  d.people = [];
  d.all.op_1 = op("op_1", "delete", "done", [["block", "done"], ["release_slot", "done", "slot 1 is free"]]);
  await page.shows("slot 1 is free");
  await sleep(150);
  assert.match(page.text(), /Deleted\./);
  assert.match(page.text(), /slot 1 is free/);
});

test("an operation that disappears while it runs has an unknown end", async () => {
  const d = office([person("eng_a", "Mira", { last_op: "op_1" })], { op_1: op("op_1", "reload", "running", [["prepare_profile", "running"]]) });
  const page = await open("engineers", "eng_a", d);
  await page.shows("Reload: running.");
  delete d.all.op_1;
  await page.shows("How it ended is not known.");
  assert.doesNotMatch(page.text(), /running/);
});

test("an older answer does not replace a newer state", async () => {
  const d = office([person("eng_a", "Mira")]), old = held();
  const page = await open("engineers", "eng_a", d);
  const now = d.engineer;
  let first = true;
  d.engineer = id => {
    if (!first) return now(id);
    first = false;
    const before = now(id);
    return old.promise.then(() => before);
  };
  await until("the page looks again by itself", () => !first);
  d.stop = () => {
    d.people = [person("eng_a", "Mira", { state: "stopped", last_op: "op_1" })];
    d.all.op_1 = op("op_1", "stop", "done", [["block", "done"]]);
    return { op: "op_1" };
  };
  page.click("Stop");
  await until("the button for a start", () => page.button("Start"));
  d.engineer = () => new Promise(() => {}); // no later answer puts it right
  old.give();
  await sleep(50);
  assert.ok(page.button("Start"), page.text());
});

test("the password stays when an older answer comes after it", async () => {
  const d = office([person("eng_a", "Mira")]), old = held();
  const page = await open("engineers", "eng_a", d);
  let asked = 0;
  const now = d.engineer;
  d.engineer = id => { asked++; const before = { ...now(id), exit_ip: "203.0.113.9" }; return old.promise.then(() => before); };
  await until("the page looks again by itself", () => asked == 1);
  d.wifi_show = () => ({ password: "made-up-password-123" });
  page.click("Show once");
  await page.shows("made-up-password-123");
  old.give();
  await sleep(30);
  assert.match(page.text(), /made-up-password-123/);
});

test("a shown password goes once somebody else has replaced it", async () => {
  const d = office([person("eng_a", "Mira")]);
  d.wifi_show = () => { d.people = [person("eng_a", "Mira", { wifi_password: "shown" })]; return { password: "made-up-password-123" }; };
  const page = await open("engineers", "eng_a", d);
  page.click("Show once");
  await page.shows("made-up-password-123");
  d.people = [person("eng_a", "Mira", { wifi_password: "ready" })];
  await until("the old one is gone", () => !page.text().includes("made-up-password-123"));
  assert.ok(page.button("Show once"));
});

test("a password that comes after the page was left is not kept", async () => {
  for (const leave of [p => p.window.dispatchEvent(new Event("pagehide")), p => { p.location.hash = ""; }]) {
    const d = office([person("eng_a", "Mira")]), answer = held();
    d.wifi_show = () => answer.promise;
    const page = await open("engineers", "eng_a", d), view = page.frame.querySelector(".office-view");
    page.click("Show once");
    leave(page);
    answer.give({ password: "made-up-password-123" });
    await sleep(30);
    assert.doesNotMatch(view.textContent + page.text(), /made-up-password-123/);
  }
});

test("Add engineer: a late answer does not take the page away", async () => {
  const d = office([person("eng_a", "Mira"), person("eng_b", "Jonas")]), answer = held();
  d.add = () => answer.promise;
  const page = await open("engineers", "add", d);
  page.click("Check and create");
  page.location.hash = "eng_a";
  await page.shows("Mira");
  answer.give({ id: "eng_b", op: "op_1" });
  await sleep(30);
  assert.equal(page.location.hash, "#eng_a");
});

test("Delete: the question does not open for somebody who is being deleted already", async () => {
  const d = office([person("eng_a", "Mira")]), answer = held();
  d.delete_preview = () => answer.promise;
  const page = await open("engineers", "eng_a", d);
  page.click("Delete…");
  d.people = [person("eng_a", "Mira", { state: "deleting", last_op: "op_1" })];
  d.all.op_1 = op("op_1", "delete", "running", [["block", "running"]]);
  await page.shows("Deletion: running.");
  answer.give({ name: "Mira", vlan: 401, cidr: "10.40.1.0/24", instance: 11, personal_rules: 0, sessions: 0, removes: [], keeps: [] });
  await sleep(30);
  assert.doesNotMatch(page.text(), /permanently/);
});

test("the list: a failed change of Follow is shown although the list was drawn again meanwhile", async () => {
  const d = office([person("eng_a", "Mira"), person("eng_b", "Jonas")]);
  d.follow = () => { d.all.op_1 = op("op_1", "follow_off", "running", [["follow_now", "running"]]); return { op: "op_1" }; };
  const page = await open("engineers", "", d);
  page.set("follow eng_a", false);
  await until("it is asked for", () => page.asked.some(a => a.name == "op"));
  d.people = [d.people[0], person("eng_b", "Jonas", { exit_ip: "203.0.113.7" })];
  await page.shows("203.0.113.7");
  assert.equal(page.input("follow eng_a").disabled, true);
  d.all.op_1 = op("op_1", "follow_off", "failed", [["follow_now", "failed", "the core did not answer"]]);
  await page.shows("the core did not answer");
  await until("it can be changed again", () => !page.input("follow eng_a").disabled);
});

test("nothing can be changed by an account that may only read", async () => {
  for (const view of ["control", "reload", "company-rules", "engineers"]) {
    const page = await open(view, view == "engineers" ? "eng_a" : "", office([person("eng_a", "Mira")]), { write: false });
    assert.deepEqual(page.frame.querySelectorAll("button").filter(b => !b.disabled).map(b => b.textContent), [], view);
    assert.equal(page.input("link"), undefined, view);
  }
});
