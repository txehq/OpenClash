'use strict';
'require view';
'require openclash-office.common as office';

/* The list, "#add" and "#<id of an engineer>". The id is not a secret; nothing else is in the address. */

const { h, fill, redraw, call, button, label, alertBox } = office;

const states = {
	setup_incomplete: [_('Setup incomplete'), 'warn'],
	online: [_('Online'), 'good'],
	stopped: [_('Stopped'), 'warn'],
	suspended: [_('Suspended'), 'bad'],
	deleting: [_('Being deleted'), 'bad'],
	unhealthy: [_('Not working'), 'bad']
};

/* These states say what is wanted. That it is so, only the operation that leads there can say, once it is done. */
const closing = {
	stopped: ['stop', _('Stopping'), _('Stop not finished'), _('Stop not confirmed')],
	suspended: ['suspend', _('Suspending'), _('Suspension not finished'), _('Suspension not confirmed')],
	deleting: ['delete', _('Being deleted'), _('Deletion not finished'), _('Deletion not confirmed')]
};

function state(e) {
	const [kind, running, unfinished, unsure] = closing[e.state] || [];
	if (e.op && e.op.kind == kind && e.op.state != 'done')
		return e.op.state == 'running' ? label(running, 'warn') : e.op.state == 'unknown' ? label(unsure, 'warn') : label(unfinished, 'bad');
	/* these begin to open the network, or run the core; when they fail, nobody says that all is off again */
	if (e.op && ['start', 'resume', 'change_subscription_stopped'].includes(e.op.kind) && e.op.state != 'done')
		return e.op.state == 'running' ? label(office.kinds[e.op.kind], 'warn') : label(unsure, 'warn');
	return label(...(states[e.state] || [e.state]));
}

/* withOp adds the operation to who should be cut off. The daemon forgets only those that were done. */
async function withOp(e) {
	if (!closing[e.state] || !e.last_op)
		return e;
	try {
		return { ...e, op: await call('op', e.last_op) };
	}
	catch (x) {
		return x.code == 'not_found' ? e : { ...e, op: { kind: closing[e.state][0], state: 'unknown', steps: [] } };
	}
}

const everybody = async () => Promise.all((await call('engineers')).engineers.map(withOp));

/* why: what the daemon says about somebody who does not work, or is not cut off yet */
const why = e => e.fault ? office.fault(e.fault) : closing[e.state] && e.op && office.words(e.op) || warning(e);

const warnings = {
	profile_refresh_failed: _('The last reload failed. The last working profile is in use.')
};

const warning = e => e.warning ? warnings[e.warning] || e.warning : null;

const network = e => _('VLAN %d · %s · instance %d').format(e.vlan, e.cidr, e.instance);

function sync(e) {
	if (e.state == 'setup_incomplete')
		return _('Waiting for setup');
	if (!e.follow)
		return _('Not following');
	if (e.follow_missing.length)
		return [label(_('Node missing'), 'bad'), h('div', { class: 'office-quiet' }, _('Last choice kept: '), e.follow_missing.join(', '))];
	return _('Following');
}

/* the daemon says nothing when it does not know */
const devices = e => Number.isInteger(e.devices) ? (e.devices == 1 ? _('1 device') : _('%d devices').format(e.devices)) : null;

const sameExit = e => e.same_exit.length ? h('div', {}, label(_('Same exit IP'), 'warn'), ' ', e.same_exit.join(', ')) : null;

const back = () => h('a', { href: '#', 'data-key': 'back' }, '← ', _('Engineers'));

/* poll calls fn every five seconds while the place is on the page and visible */
async function poll(place, fn) {
	await office.sleep(5000);
	while (office.alive(place)) {
		if (!document.hidden)
			await fn();
		await office.sleep(5000);
	}
}

async function list(root) {
	let engineers = await everybody(), shown = '', stale = false;
	const turn = office.latest(), busy = new Set();
	const errors = h('div', { 'aria-live': 'polite' }), notices = h('div', { 'aria-live': 'polite' }), rows = h('div');
	const search = h('input', { type: 'search', class: 'cbi-input-text', placeholder: _('Name, email, IP or VLAN'), 'aria-label': _('Find an engineer'), oninput: () => draw(true) });

	const follow = e => h('input', { type: 'checkbox', 'data-key': `follow ${e.id}`, 'aria-label': _('Follow Control: %s').replace('%s', () => e.name),
		checked: e.follow, disabled: !office.mayWrite() || busy.has(e.id) || !['online', 'stopped', 'suspended', 'unhealthy'].includes(e.state),
		onchange: async ev => {
			const on = ev.target.checked;
			ev.target.disabled = true;
			busy.add(e.id);
			fill(errors);
			try {
				const { op } = await call('follow', e.id, { follow: on });
				const end = await office.watch(op, rows, () => {});
				if (end?.state == 'unknown')
					fill(errors, e.name, ': ', office.lost());
				else if (end && end.state != 'done')
					fill(errors, alertBox('error', e.name, ': ', office.words(end)));
			}
			catch (x) {
				office.failed(errors, x);
			}
			busy.delete(e.id);
			await refresh(true);
		} });

	function draw(force) {
		const words = search.value.trim().toLowerCase();
		const found = engineers.filter(e => [e.name, e.email, e.exit_ip, e.cidr, `vlan ${e.vlan}`].join('\n').toLowerCase().includes(words));
		const now = JSON.stringify(found);
		if (now == shown && !force && !stale)
			return;
		shown = now;
		stale = false;
		redraw(rows, office.table([_('Engineer'), _('Network'), _('Exit IP'), _('Status'), _('Follow Control'), _('Nodes'), ''], found.map(e => [
			[h('strong', {}, e.name), h('div', { class: 'office-quiet' }, e.email)],
			[_('VLAN %d').format(e.vlan), h('div', { class: 'office-quiet' }, _('%s · instance %d').format(e.cidr, e.instance))],
			[h('span', { class: 'office-ip' }, e.exit_ip || '–'), sameExit(e)],
			[state(e), devices(e) ? h('div', { class: 'office-quiet' }, devices(e)) : null, why(e) ? h('div', { class: 'office-quiet' }, why(e)) : null],
			follow(e), sync(e),
			h('a', { class: 'btn cbi-button', href: `#${e.id}`, 'data-key': `manage ${e.id}`, 'aria-label': `${e.state == 'setup_incomplete' ? _('Finish setup') : _('Manage')}: ${e.name}` },
				e.state == 'setup_incomplete' ? _('Finish setup') : _('Manage'))
		]), engineers.length ? _('Nobody matches.') : _('No engineers yet.')));
	}

	async function refresh(force) {
		const mine = turn();
		stale ||= force; /* also when a newer request takes over */
		try {
			const now = await everybody();
			if (!mine())
				return;
			engineers = now;
			draw(false);
		}
		catch (x) {
			if (mine())
				office.failed(errors, x);
		}
	}

	/* what concerns everybody; the check looks at the whole router, so once per visit is enough */
	async function look() {
		const [check, access] = await Promise.allSettled([call('preflight'), call('office_access')]);
		const out = [];
		if (access.value?.in_force === false)
			out.push(alertBox('error', h('strong', {}, _('The office allow-list could not be set.')), ' ',
				_('Until it is, engineers may have no access to the office’s servers, or no network at all. The router tries again every minute.')));
		if (check.value && !check.value.ok)
			out.push(...office.problems(check.value.problems));
		for (const r of [check, access])
			if (r.reason)
				out.push(alertBox('warning', r.reason.message));
		fill(notices, out);
	}

	fill(root, h('div', { class: 'office-head' }, h('h2', {}, _('Engineers')),
		office.mayWrite() ? h('a', { class: 'btn cbi-button cbi-button-add', href: '#add' }, _('Add engineer')) : null),
		notices, errors, h('div', { class: 'cbi-section' }, h('p', {}, search), rows));
	draw(true);
	look();
	poll(rows, () => refresh(false));
}

async function add(root) {
	await call('engineers'); /* says at once when the office network is off */
	const errors = h('div', { 'aria-live': 'assertive' });
	const name = h('input', { type: 'text', class: 'cbi-input-text', autocomplete: 'off', maxlength: 64, required: true });
	const email = h('input', { type: 'text', inputmode: 'email', class: 'cbi-input-text', autocomplete: 'off', autocapitalize: 'off', maxlength: 254, required: true });
	const link = office.linkInput(root);
	const follow = h('input', { type: 'checkbox', checked: true });
	const inputs = { name, email, subscription: link };
	const create = button(_('Check and create'), 'save important', errors, async () => {
		Object.values(inputs).forEach(i => i.classList.remove('cbi-input-invalid'));
		try {
			await office.sendLink(link, async subscription => {
				const { id } = await call('add', null, { name: name.value.trim(), email: email.value.trim(), subscription, follow: follow.checked });
				if (office.alive(root)) /* or something else was opened meanwhile */
					location.hash = id;
			});
		}
		catch (x) {
			inputs[x.field]?.classList.add('cbi-input-invalid');
			inputs[x.field]?.focus();
			throw x;
		}
	}, { type: 'submit' });
	fill(root, back(), h('h2', {}, _('Add engineer')), errors,
		h('form', { class: 'cbi-section office-form', autocomplete: 'off', novalidate: true, onsubmit: ev => ev.preventDefault() },
			office.field(_('Name'), name), office.field(_('Work email'), email, _('The account they sign in to the portal with')),
			office.field(_('Subscription link'), link), office.field(_('Follow Control'), follow, _('Nodes chosen in Control apply to this engineer too')),
			h('div', { class: 'cbi-page-actions' }, create)));
	name.focus();
}

/* headline says in one sentence how the last operation of an engineer ended */
function headline(op) {
	const kind = office.kinds[op.kind] || op.kind;
	if (op.state == 'running')
		return alertBox('info', h('strong', {}, kind, ': ', _('running.')), ' ', _('It goes on when you leave this page.'));
	if (op.state == 'done')
		return alertBox('success', h('strong', {}, op.kind == 'delete' ? _('Deleted.') : `${kind}: ${_('done.')}`));
	/* what may still work, and what is in use now, only the daemon knows: its words, and nothing of our own */
	return alertBox('error', h('strong', {}, kind, ': ', _('not finished.')), ' ', office.words(op));
}

async function manage(root, id) {
	let e = await withOp(await call('engineer', id)), shown = '', watched = '', ended = '', drawn = '', lastSeen = null, asking = false, gone = false, hide = () => {};
	const turn = office.latest();
	const head = h('div'), notes = h('div', { 'aria-live': 'polite' }), errors = h('div', { 'aria-live': 'assertive' }),
		last = h('div', { 'aria-live': 'polite' }), access = h('div'), wifi = h('div'), removal = h('div');

	async function refresh() {
		if (gone)
			return;
		const mine = turn();
		try {
			const now = await withOp(await call('engineer', id));
			if (!mine() || gone)
				return;
			e = now;
			draw();
		}
		catch (x) {
			if (!mine())
				return;
			if (x.code != 'not_found')
				office.failed(errors, x);
			else if (!gone) {
				gone = true;
				hide();
				link.value = '';
				for (const part of [access, wifi, removal, notes, linkCard])
					fill(part);
				fill(head, h('h2', { class: 'office-break' }, e.name));
				/* the steps of the deletion stay; whatever else was going on has no end any more */
				if (lastSeen?.kind != 'delete' || lastSeen.state != 'done')
					fill(last, alertBox('info', _('This engineer has been deleted.')));
			}
		}
	}

	/* begin starts an operation and shows it */
	async function begin(name, body) {
		const { op } = await call(name, id, body);
		watched = '';
		follow(op);
		await refresh();
	}

	async function follow(op) {
		if (watched == op)
			return;
		watched = op;
		ended = '';
		const before = drawn;
		const end = await office.watch(op, last, now => {
			const text = JSON.stringify(now);
			if (watched != op || text == drawn || gone && now.kind != 'delete')
				return;
			drawn = text;
			lastSeen = now;
			const steps = office.stepList(now), ok = now.state == 'done', retry = ['failed', 'blocked'].includes(now.state);
			redraw(last, h('div', { class: 'cbi-section' }, h('h3', {}, _('Last change')), headline(now),
				ok && now.kind != 'create' && now.kind != 'delete' ? h('details', {}, h('summary', {}, _('Steps')), steps) : steps,
				retry && !gone ? button(_('Retry'), 'action important', errors, () => begin('retry')) : null));
		});
		if (watched != op)
			return;
		if (end?.state == 'unknown') {
			await refresh(); /* the engineer may be gone with it */
			if (!gone && watched == op && lastSeen?.id == op && lastSeen.state == 'running')
				fill(last, h('div', { class: 'cbi-section' }, h('h3', {}, _('Last change')), office.lost()));
			return;
		}
		if (end)
			ended = op;
		if (drawn != before)
			await refresh();
	}

	/* a retry, perhaps by somebody else, runs under the same id: an ended operation is looked at again */
	async function look() {
		if (ended && ended == watched)
			watched = '';
		await refresh();
	}

	function act(text, name, kind) {
		return button(text, kind || 'neutral', errors, () => begin(name));
	}

	function draw() {
		if (e.last_op)
			follow(e.last_op);
		const now = JSON.stringify(e);
		if (now == shown)
			return;
		shown = now;
		fill(head, h('h2', { class: 'office-break' }, e.name), h('p', { class: 'office-row' }, state(e), h('span', { class: 'office-break' }, e.email), h('span', {}, network(e)), devices(e) ? h('span', {}, devices(e)) : null,
			h('span', {}, e.exit_ip ? _('exit IP %s').format(e.exit_ip) : null), h('span', {}, e.bound ? _('has signed in to the portal') : _('has never signed in to the portal'))));
		redraw(notes,
			e.fault ? alertBox('error', h('strong', {}, _('Not working:')), ' ', office.fault(e.fault), '. ', _('The router tries again every minute.'),
				' ', button(_('Retry now'), 'action', errors, () => begin('retry'))) : null,
			e.warning ? alertBox('warning', warning(e)) : null,
			e.same_exit.length ? alertBox('warning', h('strong', {}, _('Same exit IP as:')), ' ', e.same_exit.join(', '), '. ', _('Each engineer should have their own.')) : null,
			e.follow && e.follow_missing.length ? alertBox('warning', h('strong', {}, _('The profile lacks the node chosen in Control for:')), ' ', e.follow_missing.join(', '), '. ',
				_('The last choice is kept.'), ' ', button(_('Copy again'), 'action', errors, () => begin('follow', { follow: true }))) : null);

		const up = ['online', 'unhealthy'].includes(e.state), rows = [];
		if (up)
			rows.push([act(_('Stop'), 'stop'), _('Blocked'), _('Kept'), _('View only'), _('Kept'), _('Start')]);
		if (up || e.state == 'stopped')
			rows.push([act(_('Suspend'), 'suspend'), _('Blocked'), _('Turned off'), _('Blocked'), _('Kept'), _('Resume')]);
		rows.push([button(_('Delete…'), 'negative', errors, () => confirmDelete()), _('Blocked'), _('Deleted'), _('Blocked'), _('Erased'), _('None')]);
		redraw(access, e.state == 'deleting' ? null : h('div', { class: 'cbi-section' }, h('h3', {}, _('Access')),
			h('p', { class: 'office-row' }, e.state == 'stopped' ? act(_('Start'), 'start', 'action important') : null,
				e.state == 'suspended' ? act(_('Resume'), 'resume', 'action important') : null,
				up ? [act(_('Reload profile'), 'reload', 'reload'), h('span', { class: 'office-quiet' }, _('Open connections stay up when the core allows it.'))] : null),
			office.table([_('Action'), _('Internet'), _('Wi-Fi password'), _('Portal'), _('Own rules and profile'), _('Undo')], rows)));
		/* what somebody types into or reads at the moment stays as it is */
		if (e.state == 'deleting') {
			link.value = '';
			fill(linkCard);
			fill(removal);
		}
		else if (office.mayWrite() && !linkForm.parentNode)
			fill(linkCard, linkForm);
		if (e.state == 'deleting' || !asking && (!wifi.querySelector('code') || e.wifi_password != 'shown'))
			drawWifi();
	}

	/* ---- the Wi-Fi password: in the page from the click until "Hide", and nowhere else ---- */

	function drawWifi() {
		asking = false;
		hide();
		const replace = ['online', 'unhealthy', 'stopped', 'suspended'].includes(e.state) ? button(_('Replace…'), 'neutral', errors, () => confirmReplace()) : null;
		const card = (...inside) => redraw(wifi, h('div', { class: 'cbi-section' }, h('h3', {}, _('Wi-Fi password')), ...inside));
		if (e.state == 'deleting')
			fill(wifi);
		else if (e.wifi_password == 'pending')
			card(h('p', {}, e.state == 'suspended' ? _('The Wi-Fi controller gets the new password when this engineer is resumed.') : _('The Wi-Fi controller does not have the password yet.')));
		else if (e.wifi_password == 'ready')
			card(h('p', {}, _('It can be shown one time only. After that you can only replace it.')),
				h('p', { class: 'office-row' }, button(_('Show once'), 'action important', errors, show), replace));
		else
			card(h('p', {}, _('It has been shown. To get another one, replace it.')), h('p', {}, replace));
	}

	async function show() {
		/* ready to forget it before it is asked for: the answer may come after the page is left */
		let answer, secret = null, left = false;
		const undo = office.onLeave(root, () => hide());
		hide = () => {
			left = true;
			secret?.replaceChildren();
			secret?.remove();
			secret = null;
			undo();
		};
		asking = true; /* no refresh redraws this part meanwhile */
		try {
			answer = await call('wifi_show', id);
		}
		catch (x) {
			drawWifi();
			await refresh();
			if (x.code == 'no_answer')
				x.message += ' ' + _('If the password now counts as shown, replace it.');
			throw x;
		}
		asking = false;
		if (left)
			return;
		secret = h('code', { tabindex: 0 }, answer.password);
		answer = null;
		e = { ...e, wifi_password: 'shown' };
		shown = ''; /* "ready" after this is a new password */
		turn(); /* an answer that is on its way still says "ready" */
		fill(wifi, h('div', { class: 'cbi-section' }, h('h3', {}, _('Wi-Fi password')), h('p', { class: 'office-row' }, secret,
			button(_('Hide'), 'neutral', errors, async () => { drawWifi(); await refresh(); })),
			h('p', {}, _('Write it down or hand it over now. It is not shown again.'))));
		secret.focus();
	}

	function confirmReplace() {
		asking = true;
		fill(wifi, h('div', { class: 'cbi-section' }, h('h3', {}, _('Replace the Wi-Fi password?')),
			h('p', {}, _('The old one will stop working. This engineer’s devices are disconnected until they get the new one.')),
			h('p', { class: 'office-row' }, button(_('Replace password'), 'negative important', errors, async () => { await begin('wifi_replace'); drawWifi(); }),
				button(_('Cancel'), 'neutral', errors, drawWifi))));
		wifi.querySelector('button').focus();
	}

	/* ---- the subscription link: it goes in and never comes out ---- */

	const link = office.linkInput(root), linkCard = h('div');
	const linkForm = h('form', { class: 'cbi-section office-form', autocomplete: 'off', novalidate: true, onsubmit: ev => ev.preventDefault() },
		h('h3', {}, _('Subscription link')),
		office.field(_('New link'), link, _('A link is set and is never shown. The new one replaces it only if its profile works.')),
		button(_('Check and replace'), 'save', errors, () => office.sendLink(link, subscription => begin('subscription', { subscription })), { type: 'submit' }));

	/* ---- deletion ---- */

	async function confirmDelete() {
		const p = await call('delete_preview', id);
		if (gone || e.state == 'deleting') /* somebody else was faster */
			return;
		const removes = {
			network: _('VLAN %d and network %s').format(p.vlan, p.cidr),
			instance: _('OpenClash instance %d').format(p.instance),
			profile: _('Profile and its cache'), subscription: _('Subscription link'), wifi_password: _('Wi-Fi password'),
			personal_rules: _('Own rules: %d').format(p.personal_rules), sessions: _('Open portal sessions: %d').format(p.sessions)
		};
		const keeps = {
			sign_in_account: _('Their sign-in account'), company_rules: _('Company rules and Control'), office_access: _('Office allow-list'),
			log_90_days: _('Log of who did what, for 90 days')
		};
		const bullets = (names, texts) => h('ul', {}, names.map(n => h('li', {}, texts[n] || n)));
		const typed = h('input', { type: 'text', class: 'cbi-input-text', autocomplete: 'off', spellcheck: 'false', oninput: () => { go.disabled = typed.value != p.name; } });
		const go = button(_('Delete permanently'), 'negative important', errors, async () => {
			if (typed.value != p.name)
				return;
			await begin('delete', { confirm_name: typed.value });
			fill(removal);
		}, { type: 'submit', disabled: true });
		fill(removal, h('form', { class: 'cbi-section', autocomplete: 'off', onsubmit: ev => ev.preventDefault() },
			h('h3', { class: 'office-break' }, _('Delete %s permanently?').replace('%s', () => p.name)),
			h('div', { class: 'office-lists' }, h('div', {}, h('strong', {}, _('Erased')), bullets(p.removes, removes)), h('div', {}, h('strong', {}, _('Kept')), bullets(p.keeps, keeps))),
			h('p', {}, h('label', {}, _('Type the name to confirm:'), ' ', h('strong', { class: 'office-break' }, p.name), h('br'), typed)),
			h('p', { class: 'office-row' }, go, button(_('Cancel'), 'neutral', errors, async () => fill(removal)))));
		removal.scrollIntoView({ block: 'nearest' });
		typed.focus();
	}

	fill(root, back(), head, notes, errors, last, wifi, access, removal, linkCard);
	draw();
	poll(head, look);
}

return view.extend({
	handleSave: null, handleSaveApply: null, handleReset: null,

	render: () => office.page(async (root, again) => {
		window.onhashchange = again;
		const at = location.hash.slice(1);
		if (at == 'add' && office.mayWrite())
			await add(root);
		else if (/^eng_[a-z0-9]+$/.test(at))
			await manage(root, at);
		else
			await list(root);
	})
});
