'use strict';
'require view';
'require openclash-office.common as office';

const { h, fill, redraw, call, button, label, alertBox } = office;

const ip = e => h('span', { class: 'office-ip' }, e?.exit_ip || '–');

async function control(root) {
	/* the operation first: what is read after its end is what it left */
	const op = await office.newest('control_select', 'control_profile');
	let [about, { engineers }] = await Promise.all([call('control'), call('engineers')]);
	const errors = h('div', { 'aria-live': 'assertive' }), status = h('div', { 'aria-live': 'polite' }), nodes = h('div'), result = h('div', { 'aria-live': 'polite' });
	const isSet = () => about.state != 'not_set_up', turn = office.latest(), drawing = office.latest();

	async function refresh() {
		const mine = turn(), now = await Promise.all([call('control'), call('engineers')]);
		if (!mine())
			return;
		[about, { engineers }] = now;
		await draw();
	}

	/* from a click until its result is there nothing else can be chosen */
	let busy = false, choices = [];
	function lock(on) {
		busy = on;
		for (const c of choices) {
			c.select.disabled = busy || !office.mayWrite();
			c.go.disabled = busy || !office.mayWrite() || c.select.value == c.now;
		}
		use.disabled = busy || !office.mayWrite();
	}
	async function alone(fn) {
		lock(true);
		try {
			await fn();
		}
		finally {
			lock(false);
		}
	}

	async function draw() {
		const mine = drawing();
		fill(status, !isSet() && !office.mayWrite() ? h('p', {}, _('Control is not set up.')) : null, about.state == 'unhealthy' ? alertBox('error', h('strong', {}, _('Control is not working.')), ' ', office.fault(about.fault)) : null,
			about.exit_ip ? h('p', {}, _('Exit IP %s').format(about.exit_ip)) : null);
		title.data = isSet() ? _('Subscription link') : _('Set up Control');
		note.data = isSet() ? _('A link is set and is never shown. The new one replaces it only if its profile works.') : _('Control needs a link of its own. It serves nobody itself.');
		if (!isSet()) {
			choices = [];
			return fill(nodes);
		}
		let groups;
		try {
			({ groups } = await call('selections'));
			if (!mine())
				return;
		}
		catch (x) {
			if (!mine())
				return;
			choices = [];
			return fill(nodes, h('div', { class: 'cbi-section' }, h('h3', {}, _('Nodes')), h('p', { class: 'office-break' }, x.message)));
		}
		choices = [];
		redraw(nodes, h('div', { class: 'cbi-section' }, h('h3', {}, _('Nodes')), groups.length ? groups.map(g => {
			const select = h('select', { class: 'cbi-input-select', 'data-key': `node ${g.name}`, disabled: busy || !office.mayWrite(), onchange: () => { go.disabled = busy || select.value == g.now; } },
				g.options.map(n => h('option', { value: n, selected: n == g.now }, n)));
			const go = button(_('Switch'), 'apply', errors, () => {
				const choice = { group: g.name, node: select.value }; /* once: for the request and for what is said about it */
				return alone(async () => follow((await call('select', null, choice)).op, choice));
			}, { disabled: true, 'data-key': `switch ${g.name}`, 'aria-label': _('Switch: %s').replace('%s', () => g.name) });
			const line = office.field(g.name, select);
			select.after(' ', go);
			choices.push({ select, go, now: g.now });
			return line;
		}) : h('p', {}, _('The profile has no groups to choose from.'))));
	}

	/* who got it: followers from the operation, the others from the list */
	function drawResult(op, choice) {
		if (op.kind == 'control_profile')
			return redraw(result, h('div', { class: 'cbi-section' }, h('h3', {}, _('Control profile')),
				op.state == 'running' ? alertBox('info', _('Checking the new link. It goes on when you leave this page.')) :
				op.state == 'unknown' ? office.lost() :
				op.state == 'done' ? alertBox('success', _('Control uses the new link.')) : alertBox('error', h('strong', {}, _('The new link was not taken. Enter it again to retry.')), ' ', office.words(op)),
				office.stepList(op)));
		const first = op.steps.find(s => s.name == 'select'), got = office.people(op, engineers);
		const rows = got.map(p => {
			const e = engineers.find(x => x.id == p.id);
			const missing = p.state == 'done' && e?.follow && e.follow_missing.length;
			return [p.name, office.outcome(p, missing ? label(_('No such node'), 'bad') : label(_('Done'), 'good')),
				p.message || '', ip(e),
				p.here && (['failed', 'unknown'].includes(p.state) || missing) ? again(_('Retry'), p) : null];
		});
		for (const e of engineers)
			if (!got.some(p => p.id == e.id))
				rows.push([e.name, label(_('Skipped')), e.created > op.created ? _('Added later') : !e.follow ? _('Not following') : e.state == 'setup_incomplete' ? _('Waiting for setup') : _('Not online at the time'), ip(e),
					!e.follow && ['online', 'unhealthy', 'stopped', 'suspended'].includes(e.state) ? again(_('Follow again'), e) : null]);
		redraw(result, h('div', { class: 'cbi-section' }, h('h3', { class: 'office-break' }, choice ? `${_('Who got')} “${choice.group} → ${choice.node}”` : _('Who got the last choice')),
			first?.state == 'failed' ? alertBox('error', h('strong', {}, _('The switch failed.')), ' ', office.words(op)) :
			op.state == 'unknown' ? office.lost() :
			op.state == 'running' ? alertBox('info', _('Switching. It goes on when you leave this page.')) :
			op.state != 'done' ? alertBox('warning', _('Not everybody got it.')) : null,
			first?.state == 'failed' ? null : office.table([_('Engineer'), _('Result'), _('Detail'), _('Exit IP'), ''], rows, _('No engineers yet.'))));
	}

	/* copies the nodes of Control now. Who has stopped following since is left alone by a retry. */
	const again = (text, who) => button(text, 'neutral', errors, async node => {
		if (['failed', 'unknown', 'done'].includes(who.state)) {
			({ engineers } = await call('engineers'));
			const e = engineers.find(x => x.id == who.id);
			if (!e)
				throw new office.Refused('not_found', _('%s has been deleted.').replace('%s', () => who.name));
			if (!e.follow)
				throw new office.Refused('not_following', _('%s no longer follows Control.').replace('%s', () => who.name));
		}
		const { op } = await call('follow', who.id, { follow: true });
		const end = await office.watch(op, node, () => {});
		await refresh();
		({ engineers } = await call('engineers')); /* a refresh gives way to a newer one */
		if (!end || !office.alive(node)) /* a newer result is there */
			return;
		/* done is only what the daemon calls done, and only for somebody who is still there */
		const e = engineers.find(x => x.id == who.id), missing = e?.follow && e.follow_missing.length;
		const now = { here: e != null, state: ['done', 'unknown'].includes(end.state) ? end.state : 'failed' };
		node.closest('tr').replaceChildren(...office.table(['', '', '', '', ''], [[who.name, office.outcome(now, missing ? label(_('No such node'), 'bad') : label(_('Done'), 'good')),
			now.state == 'failed' ? office.words(end) : missing ? e.follow_missing.join(', ') : '', ip(e), e && (now.state != 'done' || missing) ? again(_('Retry'), { ...who, state: 'failed' }) : null]]).querySelectorAll('td'));
	}, { 'data-key': `follow ${who.id}`, 'aria-label': `${text}: ${who.name}` });

	async function follow(id, choice) {
		let seen = null;
		const look = () => refresh().catch(x => office.failed(errors, x)); /* what was started is shown in any case */
		await look(); /* somebody may have been added since the page was opened */
		const end = await office.watch(id, result, now => { seen = now; drawResult(now, choice); });
		await look();
		if (end?.state == 'unknown')
			seen ? drawResult({ ...seen, state: 'unknown' }, choice) : fill(result, office.lost());
		else if (end)
			drawResult(end, choice);
	}

	const link = office.linkInput(root), title = document.createTextNode(''), note = document.createTextNode('');
	const use = button(_('Check and use'), 'save', errors, () => alone(() => office.sendLink(link, async subscription =>
		follow((await call('control_profile', null, { subscription })).op))), { type: 'submit' });
	const linkForm = h('form', { class: 'cbi-section office-form', autocomplete: 'off', novalidate: true, onsubmit: ev => ev.preventDefault() },
		h('h3', {}, title), office.field(_('New link'), link, note), use);

	fill(root, h('h2', {}, _('Control')), h('p', {}, _('A node chosen here is used by every engineer who follows. The existing office network is not affected.')),
		errors, status, nodes, result, office.mayWrite() ? linkForm : null);
	await draw();
	if (op?.state == 'running')
		alone(() => follow(op.id)).catch(x => office.failed(errors, x));
	else if (op)
		drawResult(op);
}

return view.extend({
	handleSave: null, handleSaveApply: null, handleReset: null,
	render: () => office.page(control)
});
