'use strict';
'require view';
'require openclash-office.common as office';

const { h, fill, redraw, call, button, label, alertBox } = office;

const types = { domain: _('Exact domain'), domain_suffix: _('Domain and subdomains'), ip_cidr: _('IP range') };
const targets = { direct: _('Direct'), proxy: _('Proxy') };

const number = ip => ip.split('.').reduce((n, part) => n * 256 + (+part), 0);

function range(value) {
	const m = /^(\d+\.\d+\.\d+\.\d+)(?:\/(\d+))?$/.exec(value);
	return m && { from: number(m[1]), size: 2 ** (32 - (m[2] ?? 32)) };
}

/* covers says that a rule never gets a turn because another one stands before it */
function covers(a, b) {
	const x = a.value.trim().toLowerCase().replace(/\.$/, ''), y = b.value.trim().toLowerCase().replace(/\.$/, '');
	if (!x || !y)
		return false;
	if (a.type == 'ip_cidr' || b.type == 'ip_cidr') {
		const r = range(x), s = range(y);
		return a.type == b.type && r != null && s != null && s.from >= r.from && s.from + s.size <= r.from + r.size;
	}
	return a.type == 'domain_suffix' ? y == x || y.endsWith('.' + x) : b.type == 'domain' && x == y;
}

async function rules(root) {
	/* the operation first: what is read after its end is what it left */
	const op = await office.newest('company_rules');
	let stored = await call('company_rules'), list, rev, busy = false;
	const errors = h('div', { 'aria-live': 'assertive' }), body = h('div'), result = h('div', { 'aria-live': 'polite' });
	const changed = () => JSON.stringify(list) != JSON.stringify(stored.rules || []);

	function take(from) {
		stored = from;
		rev = from.rev;
		list = (from.rules || []).map(r => ({ ...r }));
		draw();
	}

	/* what depends on other rows, without losing the place in the input */
	let hints = [];
	function check() {
		list.forEach((r, i) => {
			const first = list.findIndex((o, j) => j < i && covers(o, r));
			fill(hints[i], first < 0 ? null : [label(_('Never used'), 'warn'), ' ', _('Rule %d comes first and covers it.').format(first + 1)]);
		});
		publish.disabled = undo.disabled = busy || !office.mayWrite() || !changed();
	}

	function draw(at) {
		const locked = busy || !office.mayWrite();
		hints = list.map(() => h('div', { class: 'office-quiet' }));
		const choice = (r, i, key, texts, text) => h('select', { class: 'cbi-input-select', 'data-key': `${key} ${i}`, 'aria-label': `${text}, ${_('rule')} ${i + 1}`, disabled: locked,
			onchange: ev => { r[key] = ev.target.value; check(); } }, Object.entries(texts).map(([v, t]) => h('option', { value: v, selected: r[key] == v }, t)));
		const move = (i, by, sign, text) => h('button', { type: 'button', class: 'btn cbi-button', 'data-key': `${text} ${i}`, 'aria-label': `${text}: ${_('rule')} ${i + 1}`, title: text,
			disabled: locked || i + by < 0 || i + by >= list.length, onclick: () => { list.splice(i + by, 0, ...list.splice(i, 1)); draw(`${text} ${i + by}`); } }, sign);
		redraw(body, office.table(['#', _('Match'), _('Value'), _('Goes to'), ''], list.map((r, i) => [String(i + 1),
			choice(r, i, 'type', types, _('Match')),
			[h('input', { type: 'text', class: 'cbi-input-text', value: r.value, maxlength: 253, autocomplete: 'off', autocapitalize: 'off', spellcheck: 'false', disabled: locked,
				'data-key': `value ${i}`, 'aria-label': `${_('Value')}, ${_('rule')} ${i + 1}`, oninput: ev => { r.value = ev.target.value; ev.target.classList.remove('cbi-input-invalid'); check(); } }), hints[i]],
			choice(r, i, 'target', targets, _('Goes to')),
			h('div', { class: 'office-row' }, move(i, -1, '↑', _('Move up')), move(i, 1, '↓', _('Move down')),
				h('button', { type: 'button', class: 'btn cbi-button cbi-button-remove', 'data-key': `remove ${i}`, 'aria-label': `${_('Remove')}: ${_('rule')} ${i + 1}`, disabled: locked,
					onclick: () => { list.splice(i, 1); draw(list.length ? `remove ${Math.min(i, list.length - 1)}` : 'add'); } }, _('Remove')))
		]), _('No company rules.')),
			h('p', {}, h('button', { type: 'button', class: 'btn cbi-button cbi-button-add', 'data-key': 'add', disabled: locked,
				onclick: () => { list.push({ type: 'domain_suffix', value: '', target: 'direct' }); draw(`value ${list.length - 1}`); } }, _('Add rule'))));
		if (at)
			[...body.querySelectorAll('[data-key]')].find(n => n.getAttribute('data-key') == at && !n.disabled)?.focus();
		check();
	}

	async function drawResult(now) {
		const { engineers } = await call('engineers');
		if (!office.alive(result))
			return;
		const all = office.people(now, engineers), failed = now.state == 'failed';
		redraw(result, h('div', { class: 'cbi-section' }, h('h3', {}, _('Last time published')),
			now.state == 'running' ? alertBox('info', _('Publishing. It goes on when you leave this page.')) :
			now.state == 'unknown' ? office.lost() :
			failed ? alertBox('error', h('strong', {}, _('Not published.')), ' ', _('Not everybody could get the new rules, so the previous ones stay the company rules. Whoever cannot get them back is shown as “Not working” in the list of engineers.')) :
			alertBox('success', _('Published. New connections use these rules.')),
			office.table([_('Engineer'), _('Result'), _('Detail')], all.map(p => [p.name,
				office.outcome(p, failed ? label(_('Not published')) : label(_('Done'), 'good')), p.message || '']),
				_('Nobody was online. Rules apply when an engineer starts.'))));
	}

	async function follow(id) {
		lock(true);
		try {
			let seen = null;
			const end = await office.watch(id, result, now => { seen = now; return drawResult(now).catch(x => office.failed(errors, x)); });
			if (end?.state == 'unknown')
				await (seen ? drawResult({ ...seen, state: 'unknown' }) : fill(result, office.lost()));
			if (end?.state == 'done')
				take(await call('company_rules'));
		}
		finally {
			lock(false);
		}
	}

	/* while rules are published nobody can change the list: its end replaces it */
	function lock(on) {
		if (busy != on) {
			busy = on;
			draw();
		}
	}

	const publish = button(_('Publish to all'), 'apply important', errors, async () => {
		try {
			lock(true);
			const { op } = await call('set_company_rules', null, { rev, rules: list });
			await follow(op);
		}
		catch (x) {
			lock(false);
			const at = /^rules\[(\d+)\]\.(\w+)$/.exec(x.field || '');
			const input = at && [...body.querySelectorAll('[data-key]')].find(n => n.getAttribute('data-key') == `${at[2]} ${at[1]}`);
			if (input) {
				input.classList.add('cbi-input-invalid');
				input.focus();
				x.message = `${_('Rule %d').format(+at[1] + 1)}: ${x.message}`;
			}
			if (x.code != 'stale_rev')
				throw x;
			fill(errors, alertBox('warning', h('strong', {}, _('Someone else has changed the company rules.')), ' ', _('Your changes are not published.'), ' ',
				button(_('Discard mine and load theirs'), 'neutral', errors, async () => take(await call('company_rules')))));
		}
		finally {
			setTimeout(check);
		}
	});
	const undo = button(_('Undo changes'), 'reset', errors, async () => { take(stored); setTimeout(check); });

	fill(root, h('div', { class: 'office-head' }, h('h2', {}, _('Company rules')), h('div', { class: 'office-row' }, undo, publish)),
		h('p', {}, _('They come before every engineer’s own rules. The first match wins.')), errors, h('div', { class: 'cbi-section' }, body), result);
	take(stored);
	if (op?.state == 'running')
		follow(op.id).catch(x => office.failed(errors, x));
	else if (op)
		await drawResult(op);
	window.onbeforeunload = () => root.contains(body) && changed() ? '' : undefined;
}

return view.extend({
	handleSave: null, handleSaveApply: null, handleReset: null,
	render: () => office.page(rules)
});
