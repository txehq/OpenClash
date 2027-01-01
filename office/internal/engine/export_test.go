package engine

// AccessSettled says that the office allow-list was tried. Until then a test must not change
// what the engine reads.
func (e *Engine) AccessSettled() bool {
	e.access.mu.Lock()
	defer e.access.mu.Unlock()
	return e.access.known || e.access.err != nil
}

// Idle says that no worker has anything to do right now. One that waits for its next try counts
// as idle.
func (e *Engine) Idle() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, w := range e.workers {
		w.mu.Lock()
		busy := w.cancel != nil || len(w.jobs) > 0 || len(w.wake) > 0
		w.mu.Unlock()
		if busy {
			return false
		}
	}
	return true
}

// SetFaults gives a worker these faults one after the other, and returns what it writes once the disk
// works again.
func (e *Engine) SetFaults(id string, texts ...string) (later func() error) {
	w := &worker{e: e, id: id}
	for _, t := range texts {
		w.setFault(t)
	}
	return w.owed
}

// Redo cuts an engineer off and lets their worker begin anew, as closing everyone does.
func (e *Engine) Redo(id string) { e.worker(id).redo() }

var ResultOr = resultOr
