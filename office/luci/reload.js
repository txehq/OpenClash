'use strict';
'require view';
'require openclash-office.common as office';

const { h, fill, redraw, call, button, label, alertBox } = office;

async function reload(root) {
	let [{ engineers }, op] = await Promise.all([call('engineers'), office.newest('reload_all')]);
	const errors = h('div', { 'aria-live': 'assertive' }), result = h('div', { 'aria-live': 'polite' });
	const retried = {}; /* engineer id: the operation that followed a failure */

	function draw(now) {
		op = now;
		const all = office.people(op, engineers).map(p => {
			const later = retried[p.id], bad = later?.steps.find(s => s.state == 'failed');
			return !later ? p : { ...p, state: later.state == 'blocked' ? 'failed' : later.state, message: bad ? office.message(bad.message) : '' };
		});
		const counted = all.filter(p => !p.skipped), done = counted.filter(p => p.state == 'done').length;
		const count = _('%d of %d reloaded.').format(done, counted.length);
		redraw(result, h('div', { class: 'cbi-section' },
			op.state == 'running' ? alertBox('info', h('strong', {}, count), ' ', _('It goes on when you leave this page.')) :
			alertBox(done == counted.length ? 'success' : 'warning', h('strong', {}, count), ' ', done == counted.length ? null : _('What happened to the others is below.')),
			h('p', { class: 'office-quiet' }, _('Started %s').format(new Date(op.created).toLocaleString())),
			office.table([_('Engineer'), _('Result'), _('Detail'), ''], all.map(p => [p.name,
				p.skipped ? label(_('Skipped')) : p.state == 'done' ? label(_('Reloaded'), 'good') : label(...office.stepLabels[p.state]), p.message || '',
				p.here && p.state == 'failed' && op.state != 'running' ? button(_('Retry'), 'neutral', errors, async () => {
					const { op: id } = await call('reload', p.id);
					await office.watch(id, result, later => { retried[p.id] = later; draw(op); });
				}, { 'data-key': `retry ${p.id}`, 'aria-label': `${_('Retry')}: ${p.name}` }) : null]), _('Nobody was online.'))));
	}

	async function follow(id) {
		await office.watch(id, result, draw);
		({ engineers } = await call('engineers'));
		draw(op);
	}

	fill(root, h('div', { class: 'office-head' }, h('h2', {}, _('Reload')), button(_('Reload all'), 'reload important', errors, async () => {
		const { op: id } = await call('reload_all');
		Object.keys(retried).forEach(k => delete retried[k]);
		await follow(id);
	})), h('p', {}, _('Fetches every online engineer’s profile again. One that does not work is not used: the last working one stays.')), errors, result);
	if (op?.state == 'running')
		follow(op.id);
	else if (op)
		draw(op);
	else
		fill(result, h('div', { class: 'cbi-section' }, h('p', {}, _('No reload to show.'))));
}

return view.extend({
	handleSave: null, handleSaveApply: null, handleReset: null,
	render: () => office.page(reload)
});
