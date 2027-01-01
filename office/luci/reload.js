'use strict';
'require view';
'require openclash-office.common as office';

const { h, fill, redraw, call, button, label, alertBox } = office;

async function reload(root) {
	let op = await office.newest('reload_all'), { engineers } = await call('engineers');
	const errors = h('div', { 'aria-live': 'assertive' }), result = h('div', { 'aria-live': 'polite' });
	let retried = {}; /* of this run, by engineer id: the operation that followed a failure */
	const run = office.latest();

	function draw(now) {
		op = now;
		const all = office.people(op, engineers).map(p => {
			const later = retried[p.id], bad = later?.steps.find(s => s.state == 'failed');
			return !later ? p : { ...p, state: later.state == 'blocked' ? 'failed' : later.state, message: bad ? office.words(later) : '' };
		});
		const counted = all.filter(p => !p.skipped && p.here), done = counted.filter(p => p.state == 'done').length;
		const count = _('%d of %d reloaded.').format(done, counted.length);
		redraw(result, h('div', { class: 'cbi-section' },
			op.state == 'running' ? alertBox('info', h('strong', {}, count), ' ', _('It goes on when you leave this page.')) :
			op.state == 'unknown' ? office.lost() :
			alertBox(done == counted.length ? 'success' : 'warning', h('strong', {}, count), ' ', done == counted.length ? null : _('What happened to the others is below.')),
			h('p', { class: 'office-quiet' }, _('Started %s').format(new Date(op.created).toLocaleString())),
			office.table([_('Engineer'), _('Result'), _('Detail'), ''], all.map(p => [p.name,
				office.outcome(p, label(_('Reloaded'), 'good')), p.message || '',
				p.here && ['failed', 'unknown'].includes(p.state) && op.state != 'running' ? button(_('Retry'), 'neutral', errors, async () => {
					const mine = retried; /* after "Reload all" this is the result of an older run */
					const show = later => {
						if (mine === retried) {
							mine[p.id] = later;
							draw(op);
						}
					};
					const { op: id } = await call('reload', p.id);
					const end = await office.watch(id, result, show);
					const now = await call('engineers');
					engineers = now.engineers;
					if (end)
						show(end);
				}, { 'data-key': `retry ${p.id}`, 'aria-label': `${_('Retry')}: ${p.name}` }) : null]), _('Nobody was online.'))));
	}

	async function follow(id) {
		const mine = run();
		let seen = null;
		retried = {};
		/* somebody may have been added since the page was opened. What was started is shown in any case. */
		const look = async () => {
			try {
				({ engineers } = await call('engineers'));
			}
			catch (x) {
				office.failed(errors, x);
			}
		};
		await look();
		const end = await office.watch(id, result, now => {
			if (mine())
				draw(seen = now);
		});
		await look();
		if (!end || !mine())
			return;
		if (end.state != 'unknown')
			draw(end);
		else if (seen)
			draw({ ...seen, state: 'unknown' });
		else
			fill(result, office.lost());
	}

	fill(root, h('div', { class: 'office-head' }, h('h2', {}, _('Reload')), button(_('Reload all'), 'reload important', errors, async () => {
		const { op: id } = await call('reload_all');
		await follow(id);
	})), h('p', {}, _('Fetches every online engineer’s profile again. One that does not work is not used: the last working one stays.')), errors, result);
	if (op?.state == 'running')
		follow(op.id).catch(x => office.failed(errors, x));
	else if (op)
		draw(op);
	else
		fill(result, h('div', { class: 'cbi-section' }, h('p', {}, _('No reload to show.'))));
}

return view.extend({
	handleSave: null, handleSaveApply: null, handleReset: null,
	render: () => office.page(reload)
});
