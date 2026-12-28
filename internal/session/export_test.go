package session

// SetLayerHostForTest rewrites the recorded host name of a verified layer so
// tests can simulate a host whose identity changed between connections.
func SetLayerHostForTest(s *Session, index int, host string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if index >= 0 && index < len(s.layers) {
		l := s.layers[index]
		l.Host = host
		s.layers[index] = l
	}
}
