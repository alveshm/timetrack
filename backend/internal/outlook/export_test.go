package outlook

import "time"

// SetClockForTest troca o relógio do serviço.
func (s *Service) SetClockForTest(now func() time.Time) { s.now = now }
