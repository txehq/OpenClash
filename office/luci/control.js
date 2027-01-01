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
	const isSet = () => about.state != 'not_set_up';

	async function refresh() {
		[about, { engineers }] = await Promise.all([call('control'), call('engineers')]);
		await draw();
	}

	async function draw() {
		fill(status, !isSet() && !office.mayWrite() ? h('p', {}, _('Control is not set up.')) : null, about.state == 'unhealthy' ? alertBox('error', h('strong', {}, _('Control is not working.')), ' ', office.fault(about.fault), '. ', _('Followers keep their last nodes.')) : null,
			about.exit_ip ? h('p', {}, _('Exit IP %s').format(about.exit_ip)) : null);
		title.data = isSet() ? _('Subscription link') : _('Set up Control');
		note.data = isSet() ? _('A link is set and is never shown. The new one replaces it only if its profile works.') : _('Control needs a link of its own. It serves nobody itself.');
		if (!isSet())
			return fill(nodes);
		let groups;
		try {
			({ groups } = await call('selections'));
		}
		catch (x) {
			return fill(nodes, h('div', { class: 'cbi-section' }, h('h3', {}, _('Nodes')), h('p', { class: 'office-break' }, x.message)));
		}
		redraw(nodes, h('div', { class: 'cbi-section' }, h('h3', {}, _('Nodes')), groups.length ? groups.map(g => {
			const select = h('select', { class: 'cbi-input-select', 'data-key': `node ${g.name}`, disabled: !office.mayWrite(), onchange: () => { go.disabled = select.value == g.now; } },
				g.options.map(n => h('option', { value: n, selected: n == g.now }, n)));
			const go = button(_('Switch'), 'apply', errors, async () => {
				const { op } = await call('select', null, { group: g.name, node: select.value });
				await follow(op, { group: g.name, node: select.value });
			}, { disabled: true, 'data-key': `switch ${g.name}`, 'aria-label': _('Switch: %s').replace('%s', () => g.name) });
			const line = office.field(g.name, select);
			select.after(' ', go);
			return line;
		}) : h('p', {}, _('The profile has no groups to choose from.'))));
	}

	/* who got it: followers from the operation, the others from the list */
	function drawResult(op, choice) {
		if (op.kind == 'control_profile')
			return redraw(result, h('div', { class: 'cbi-section' }, h('h3', {}, _('Control profile')),
				op.state == 'running' ? alertBox('info', _('Checking the new link. It goes on when you leave this page.')) :
				op.state == 'done' ? alertBox('success', _('Control uses the new link.')) : alertBox('error', _('The new link was not taken. Enter it again to retry.')),
				office.stepList(op)));
		const first = op.steps.find(s => s.name == 'select'), got = office.people(op, engineers);
		const rows = got.map(p => {
			const e = engineers.find(x => x.id == p.id);
			const missing = p.state == 'done' && e?.follow && e.follow_missing.length;
			return [p.name, p.skipped ? label(_('Skipped')) : missing ? label(_('No such node'), 'bad') : p.state == 'done' ? label(_('Done'), 'good') : label(...office.stepLabels[p.state]),
				p.message || '', ip(e),
				p.here && (p.state == 'failed' || missing) ? again(_('Retry'), p) : null];
		});
		for (const e of engineers)
			if (!got.some(p => p.id == e.id))
				rows.push([e.name, label(_('Skipped')), !e.follow ? _('Not following') : e.state == 'setup_incomplete' ? _('Waiting for setup') : _('Not online at the time'), ip(e),
					!e.follow && ['online', 'unhealthy', 'stopped', 'suspended'].includes(e.state) ? again(_('Follow again'), e) : null]);
		redraw(result, h('div', { class: 'cbi-section' }, h('h3', { class: 'office-break' }, choice ? `${_('Who got')} “${choice.group} → ${choice.node}”` : _('Who got the last choice')),
			first?.state == 'failed' ? alertBox('error', h('strong', {}, _('The node was not switched.')), ' ', first.message, ' ', _('Nobody’s node has changed.')) :
			op.state == 'running' ? alertBox('info', _('Switching. It goes on when you leave this page.')) :
			op.state != 'done' ? alertBox('warning', _('Not everybody got it.')) : null,
			first?.state == 'failed' ? null : office.table([_('Engineer'), _('Result'), _('Detail'), _('Exit IP'), ''], rows, _('No engineers yet.'))));
	}

	/* copies the nodes of Control now. Who has stopped following since is left alone by a retry. */
	const again = (text, who) => button(text, 'neutral', errors, async node => {
		if (who.state == 'failed' || who.state == 'done') {
			({ engineers } = await call('engineers'));
			if (!engineers.find(x => x.id == who.id)?.follow)
				throw new office.Refused('not_following', _('%s no longer follows Control.').replace('%s', () => who.name));
		}
		const { op } = await call('follow', who.id, { follow: true });
		const end = await office.watch(op, node, () => {});
		await refresh();
		const e = engineers.find(x => x.id == who.id), bad = end?.steps.find(s => s.state == 'failed');
		const missing = e?.follow && e.follow_missing.length;
		node.closest('tr').replaceChildren(...office.table(['', '', '', '', ''], [[who.name, bad ? label(_('Failed'), 'bad') : missing ? label(_('No such node'), 'bad') : label(_('Done'), 'good'),
			bad ? office.message(bad.message) : missing ? e.follow_missing.join(', ') : '', ip(e), bad || missing ? again(_('Retry'), { ...who, state: 'failed' }) : null]]).querySelectorAll('td'));
	}, { 'data-key': `follow ${who.id}`, 'aria-label': `${text}: ${who.name}` });

	async function follow(id, choice) {
		const end = await office.watch(id, result, now => drawResult(now, choice));
		await refresh();
		if (end)
			drawResult(end, choice);
	}

	const link = office.linkInput(), title = document.createTextNode(''), note = document.createTextNode('');
	const linkForm = h('form', { class: 'cbi-section office-form', autocomplete: 'off', novalidate: true, onsubmit: ev => ev.preventDefault() },
		h('h3', {}, title), office.field(_('New link'), link, note),
		button(_('Check and use'), 'save', errors, async () => {
			const { op } = await call('control_profile', null, { subscription: link.value.trim() });
			link.value = '';
			await follow(op);
		}, { type: 'submit' }));

	fill(root, h('h2', {}, _('Control')), h('p', {}, _('A node chosen here is used by every engineer who follows. The existing office network is not affected.')),
		errors, status, nodes, result, office.mayWrite() ? linkForm : null);
	await draw();
	if (op?.state == 'running')
		follow(op.id);
	else if (op)
		drawResult(op);
}

return view.extend({
	handleSave: null, handleSaveApply: null, handleReset: null,
	render: () => office.page(control)
});
