package slurp

// searchAgainWhereDue sends each unfound job whose daily retry is due back to search. Searches still wait their
// turn, so a day's worth due at once doesn't burst Soulseek.
func (s *Slurper) searchAgainWhereDue() {
	now := s.Now()
	isAnyDue := false
	for _, j := range s.Store.Get().Jobs {
		next := j.NextSearch()
		isAnyDue = isAnyDue || !next.IsZero() && !now.Before(next)
	}
	if !isAnyDue {
		return
	}
	_ = s.Store.Update(func(st State) State {
		jobs := make([]Job, len(st.Jobs))
		for i, j := range st.Jobs {
			next := j.NextSearch()
			isDue := !next.IsZero() && !now.Before(next)
			if isDue {
				if j.UnfoundSince.IsZero() {
					j.UnfoundSince = j.Changed
				}
				j = j.sentBackToStart(now)
			}
			jobs[i] = j
		}
		st.Jobs = jobs
		return st
	})
}
