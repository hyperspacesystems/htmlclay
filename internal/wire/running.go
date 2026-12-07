package wire

// RunningWork counts the AI requests in flight. An update or port restart stops
// all of them, so the app asks before it restarts while this is above zero.
func (s *Core) RunningWork() int {
	s.AIEdit.Mu.Lock()
	defer s.AIEdit.Mu.Unlock()
	return len(s.AIEdit.Running)
}
