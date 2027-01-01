'use strict';
'require baseclass';

/*
 * What the office network's pages share. Names, addresses, rules and messages come from people and
 * from profiles. LuCI's own E() and dom.content() take a plain string as HTML, so these pages
 * use h(), which makes text of every string.
 */

const style = `
.office-head, .office-row { display: flex; flex-wrap: wrap; gap: .5em 1em; align-items: center }
.office-head { justify-content: space-between }
.office-head h2 { margin: 0 }
.office-quiet { opacity: .75; font-size: 90% }
.office-break { overflow-wrap: anywhere }
.office-steps { list-style: none; margin: .5em 0; padding: 0 }
.office-steps li { display: flex; gap: .75em; padding: .4em 0; align-items: baseline }
.office-steps .label { flex: 0 0 5.5em; text-align: center }
.office-form { max-width: 48em }
.office-lists { display: flex; flex-wrap: wrap; gap: 0 3em }
.office-lists ul { margin: .25em 0 1em 1.5em; list-style: disc }
.office-secret { -webkit-text-security: disc }
.office-page .label { text-transform: none; font-size: 12px }
.office-page .label.bad { background: #b3261e; color: #fff }
.office-page .label.warn { background: #8a5300; color: #fff }
.office-page .label.good { background: #1b6e42; color: #fff }
.office-page .alert-message { margin: .75em 0 }
.office-page code { user-select: all }
.office-page :focus-visible { outline: 2px solid var(--primary-color-high, #0069d6); outline-offset: 2px }
.office-ip { white-space: nowrap }
@media (max-width: 700px) {
	.office-page input[type=text], .office-page input[type=search], .office-page select { width: 100%; max-width: 100%; box-sizing: border-box }
	.office-page .table, .office-page .table .tr { display: block }
	.office-page .table .table-titles { display: none }
	.office-page .table .tr { padding: .5em 0; border-top: 1px solid var(--border-color-medium, #ccc) }
	.office-page .table .td { display: flex; gap: 1em; border: 0; padding: .25em 0; width: auto }
	.office-page .table .td:empty { display: none }
	.office-page .table .td[data-title]::before { content: attr(data-title); flex: 0 0 7em; font-weight: bold }
	.office-page .table .td > div { min-width: 0; flex: 1 }
}
`;

/* h(tag, attributes, ...children): a function as onX listens, false leaves an attribute out */
function h(tag, attrs, ...children) {
	const node = document.createElement(tag);
	for (const [name, value] of Object.entries(attrs || {})) {
		if (typeof value == 'function')
			node.addEventListener(name.slice(2), value);
		else if (value === true)
			node.setAttribute(name, '');
		else if (value !== false && value != null)
			node.setAttribute(name, value);
	}
	fill(node, children);
	return node;
}

function fill(node, ...children) {
	node.replaceChildren(...children.flat(Infinity).filter(c => c != null && c !== false && c !== '')
		.map(c => c instanceof Node ? c : document.createTextNode(String(c))));
	return node;
}

/* redraw replaces what is in a node and leaves the keyboard where it was */
function redraw(node, ...children) {
	const key = node.contains(document.activeElement) && document.activeElement.getAttribute('data-key');
	fill(node, ...children);
	if (key)
		[...node.querySelectorAll('[data-key]')].find(n => n.getAttribute('data-key') == key)?.focus();
}

class Refused extends Error {
	constructor(code, message, field) {
		super(message);
		this.code = code;
		this.field = field;
	}
}

/* call asks the daemon. Everything is a POST with LuCI's token: nothing gets into an address. */
async function call(name, id, body) {
	const form = new URLSearchParams({ token: L.env.token, call: name });
	if (id != null)
		form.set('id', id);
	if (body != null)
		form.set('body', JSON.stringify(body));
	let res, data = null;
	try {
		res = await fetch(L.url('admin/services/openclash-office/api'),
			{ method: 'POST', body: form, cache: 'no-store', credentials: 'same-origin', signal: AbortSignal.timeout(60000) });
		data = await res.json().catch(() => null);
	}
	catch (e) {
		throw new Refused('no_answer', _('The router did not answer.'));
	}
	if (res.status == 403 && res.headers.get('X-LuCI-Login-Required') == 'yes') {
		L.notifySessionExpiry();
		throw new Refused('signed_out', _('Your session has ended. Log in again.'));
	}
	if (data?.error)
		throw new Refused(data.error.code, data.error.message, data.error.field);
	if (!res.ok || data == null)
		throw new Refused('no_answer', res.status == 403 ? _('The router refused this. Load the page again.') : _('The router gave no usable answer.'));
	return data;
}

const sleep = ms => new Promise(done => setTimeout(done, ms));

const mayWrite = () => L.hasViewPermission() === true;

const alertBox = (kind, ...children) => h('div', { class: `alert-message ${kind}`, role: kind == 'error' ? 'alert' : 'status' }, ...children);

const label = (text, kind) => h('span', { class: `label ${kind || ''}` }, text);

/* button runs an action once at a time; what goes wrong is shown in the element errors */
function button(text, kind, errors, action, attrs) {
	const node = h('button', Object.assign({ type: 'button', class: `btn cbi-button cbi-button-${kind}`, 'data-key': text, disabled: !mayWrite() }, attrs, {
		onclick: async () => {
			node.disabled = true;
			fill(errors);
			try {
				await action(node);
			}
			catch (e) {
				failed(errors, e);
			}
			finally {
				node.disabled = false;
			}
		}
	}), text);
	return node;
}

function failed(errors, e) {
	if (!(e instanceof Refused))
		console.error(e);
	fill(errors, alertBox('error', e instanceof Refused ? e.message : _('This page has a fault. Load it again.')));
}

const table = (titles, rows, empty) => h('table', { class: 'table cbi-section-table' },
	h('tr', { class: 'tr table-titles' }, titles.map(t => h('th', { class: 'th' }, t))),
	rows.length ? rows.map(cells => h('tr', { class: 'tr' }, cells.map((c, i) => h('td', { class: 'td office-break', 'data-title': titles[i] || false }, Array.isArray(c) ? h('div', {}, c) : c)))) :
		h('tr', { class: 'tr placeholder' }, h('td', { class: 'td', colspan: titles.length }, empty)));

const field = (title, input, note) => {
	input.id ||= 'office-' + Math.random().toString(36).slice(2);
	return h('div', { class: 'cbi-value' }, h('label', { class: 'cbi-value-title', for: input.id }, title),
		h('div', { class: 'cbi-value-field' }, input, note ? h('div', { class: 'cbi-value-description' }, note) : null));
};

/* onLeave runs fn when the view goes, and when the browser leaves the document, which it may keep for its back button */
function onLeave(root, fn) {
	const undo = () => {
		window.removeEventListener('pagehide', fn);
		root.removeEventListener('office-leave', left);
	};
	const left = () => { undo(); fn(); };
	window.addEventListener('pagehide', fn);
	root.addEventListener('office-leave', left);
	return undo;
}

/* A link is a secret, but not a password that a browser should offer to store. Leaving the page forgets it. */
function linkInput(root) {
	const input = h('input', { type: 'text', class: 'cbi-input-text office-secret', autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false',
		placeholder: 'https://', maxlength: 4096, 'data-key': 'link', required: true });
	onLeave(root, () => { input.value = ''; });
	return input;
}

/* sendLink hands the link to send. What was refused stays for another try. */
async function sendLink(input, send) {
	input.disabled = true;
	try {
		await send(input.value.trim());
		input.value = '';
	}
	finally {
		input.disabled = false;
	}
}

/* latest() makes a counter of requests: const mine = turn(); ...; if (!mine()) a newer one has begun */
function latest() {
	let last = 0;
	return () => {
		const mine = ++last;
		return () => mine == last;
	};
}

const steps = {
	create_instance: _('Create the OpenClash instance'),
	import_profile: _('Load the profile'),
	create_network: _('Create the network'),
	create_wifi: _('Create the Wi-Fi password'),
	start_instance: _('Start the instance'),
	apply_rules: _('Apply company and own rules'),
	follow: _('Copy the nodes chosen in Control'),
	follow_now: _('Copy the nodes chosen in Control'),
	check_exit: _('Check the exit IP'),
	open_network: _('Open the network'),
	prepare_profile: _('Fetch and check the profile'),
	load_profile: _('Load the profile'),
	check_profile: _('Check that it works'),
	keep_profile: _('Keep the new profile'),
	block: _('Block traffic'),
	stop_instance: _('Stop the instance'),
	end_sessions: _('End portal sessions'),
	disable_wifi: _('Turn off the Wi-Fi password'),
	delete_wifi: _('Delete the Wi-Fi password'),
	erase: _('Erase the profile, rules and network'),
	release_slot: _('Release the slot'),
	replace_wifi: _('Replace the Wi-Fi password'),
	select: _('Switch the node in Control'),
	set_access: _('Set the office allow-list')
};

const kinds = {
	create: _('Setup'), start: _('Start'), resume: _('Resume'), reload: _('Reload'), stop: _('Stop'), suspend: _('Suspend'),
	follow_on: _('Follow Control'), follow_off: _('Stop following Control'), delete: _('Deletion'),
	change_subscription: _('New subscription link'), change_subscription_stopped: _('New subscription link'),
	replace_wifi_password: _('New Wi-Fi password'), control_profile: _('Control profile')
};

const stepLabels = {
	pending: [_('Waiting')], running: [_('Running'), 'warn'], done: [_('Done'), 'good'], failed: [_('Failed'), 'bad'], unknown: [_('Unknown'), 'warn']
};

/* the daemon's message of a step, with its marks and the name of a step put into words */
function message(text) {
	const missing = /^node_missing: (.*)$/.exec(text || ''), step = /^([a-z_]+): (.*)$/s.exec(text || '');
	if (step && steps[step[1]])
		return `${steps[step[1]]}: ${step[2]}`;
	return missing ? _('The profile has no such node for: %s. The last choice is kept.').replace('%s', () => missing[1]) : text;
}

/* why somebody is blocked: the daemon names an operation and its step, or gives a reason */
function fault(text) {
	const at = /^[a-z_]+ failed at ([a-z_]+)$/.exec(text || '');
	return at ? _('Failed: %s').replace('%s', () => steps[at[1]] || at[1]) : message(text);
}

/* what the daemon says about the steps that failed, and about what may still work: its words, nothing added */
const words = op => op.steps.filter(s => s.state == 'failed').map(s => `${steps[s.name] || s.name}: ${s.message ? message(s.message) : _('failed')}`).join(' ');

const stepList = op => h('ol', { class: 'office-steps' }, op.steps.map(s => h('li', {}, label(...(stepLabels[s.state] || [s.state])),
	h('span', { class: 'office-break' }, steps[s.name] || s.name, s.message && s.state != 'failed' ? h('div', { class: 'office-quiet' }, message(s.message)) : null))));

/* The view a node belongs to goes when another one is opened; an answer that comes later is dropped. */
const views = new WeakSet();
const alive = node => views.has(node.closest('.office-view'));

/*
 * watch shows an operation until it ends or its place on the page is gone. It returns the ended one, or
 * null when the page does not ask any more. An operation that the daemon does not have any more, as
 * after a deletion, comes back with the state "unknown": nobody can say that it was done.
 */
async function watch(id, place, draw) {
	let last = '';
	for (;;) {
		let op = null;
		try {
			op = await call('op', id);
		}
		catch (e) {
			if (e.code == 'signed_out' || e.code == 'off')
				return null;
			if (e.code == 'not_found')
				return alive(place) ? { id, state: 'unknown', steps: [] } : null;
			/* the daemon or the connection is away for a moment; the operation goes on */
		}
		if (!alive(place))
			return null;
		const now = JSON.stringify(op);
		if (op && now != last) {
			last = now;
			await draw(op);
			if (!alive(place))
				return null;
		}
		if (op && op.state != 'running')
			return op;
		await sleep(1000);
	}
}

/* the newest shared operation of a kind, running or ended, or null */
async function newest(...wanted) {
	try {
		const all = (await call('ops')).ops.filter(op => wanted.includes(op.kind));
		return all.find(op => op.state == 'running') || all.sort((a, b) => a.created < b.created ? 1 : -1)[0] || null;
	}
	catch (e) {
		if (e.code == 'not_found')
			return null;
		throw e;
	}
}

/* parts of a shared operation that belong to one engineer: [{ id, name, state, message }] */
const people = (op, engineers) => op.steps.filter(s => s.name.includes(':')).map(s => {
	const id = s.name.slice(s.name.indexOf(':') + 1);
	const skipped = /^skipped: (.*)$/.exec(s.message || '');
	const state = op.state == 'unknown' && ['pending', 'running'].includes(s.state) ? 'unknown' : s.state;
	return { id, name: engineers.find(e => e.id == id)?.name || _('Deleted engineer'), here: engineers.some(e => e.id == id),
		state, skipped: skipped != null, message: skipped ? skipped[1] : message(s.message) };
});

/* outcome is the label of one of these; done is the one for success */
const outcome = (p, done) => !p.here ? label(_('Deleted')) : p.skipped ? label(_('Skipped')) : p.state == 'done' ? done : label(...(stepLabels[p.state] || [p.state]));

const lost = () => alertBox('warning', _('The router does not have this change any more. How it ended is not known.'));

/*
 * What the check found, by what it means. The daemon gives out the lowest free slot. It refuses while
 * there is a problem without a slot, or one with that slot. Only a missing sign-in stops nobody.
 */
const noSignIn = p => p.field == 'issuer' && p.message.startsWith('issuer and client_id are not set');

function problems(list) {
	const box = (kind, title, found) => found.length ? alertBox(kind, h('strong', {}, title), h('ul', {}, found.map(p =>
		h('li', { class: 'office-break' }, p.slot ? _('Slot %d').format(p.slot) + ': ' : null, p.message)))) : null;
	return [
		box('error', _('No engineer can be added until this is solved:'), list.filter(p => !p.slot && !noSignIn(p))),
		box('warning', _('Each of these concerns one engineer slot. While the next free slot has one, no engineer can be added:'), list.filter(p => p.slot)),
		box('warning', _('This does not stop adding engineers:'), list.filter(noSignIn))
	];
}

/* The page while the office network is off. Only the button turns it on. */
async function offPage(root, again) {
	const errors = h('div'), check = h('div', { 'aria-live': 'polite' }, h('em', { class: 'spinning' }, _('Checking this router…')));
	fill(root, h('h2', {}, _('Office Network')),
		h('div', { class: 'cbi-section' },
			h('p', {}, _('The office network gives each engineer their own network, OpenClash instance, exit IP and Wi-Fi password.')),
			h('p', {}, _('Turning it on starts its service. Firewall rules and a network are added with the first engineer. Existing networks do not change.')),
			h('h3', {}, _('Check of this router')), check, errors,
			button(_('Turn on'), 'apply important', errors, async () => {
				await call('turn_on');
				for (let i = 0; i < 30; i++) {
					try {
						await call('engineers');
						return alive(root) ? again() : null; /* not over what was opened meanwhile */
					}
					catch (e) {
						if (e.code != 'not_running')
							throw e;
					}
					await sleep(1000);
				}
				throw new Refused('not_running', _('It is turned on, but its service has not started. See the system log.'));
			})));
	try {
		const found = await call('preflight');
		fill(check, found.ok ? alertBox('success', _('No problems found.')) : problems(found.problems));
	}
	catch (e) {
		fill(check, alertBox('warning', e.code == 'off' ? _('The check could not run. It runs again once the office network is on.') : e.message));
	}
}

/* page is the frame of every view: draw(root) fills it. Off and not running look the same on all. */
function page(draw) {
	const frame = h('div', { class: 'office-page cbi-map' });
	let root = null;
	const again = async () => {
		if (root) {
			views.delete(root);
			root.dispatchEvent(new Event('office-leave'));
		}
		const mine = root = h('div', { class: 'office-view' });
		views.add(mine);
		fill(frame, h('style', {}, style), mine);
		try {
			await draw(mine, again);
		}
		catch (e) {
			if (!alive(mine))
				return;
			if (e.code == 'off')
				return offPage(mine, again);
			const errors = h('div');
			failed(errors, e);
			fill(mine, h('h2', {}, _('Office Network')), errors, button(_('Try again'), 'neutral', h('div'), again, { disabled: false }));
		}
	};
	return again().then(() => frame);
}

return baseclass.extend({
	Refused, h, fill, redraw, call, sleep, mayWrite, alertBox, label, button, failed, table, field, onLeave, linkInput, sendLink, latest, kinds, stepLabels, stepList, words, message, fault,
	alive, watch, newest, people, outcome, lost, problems, page
});
