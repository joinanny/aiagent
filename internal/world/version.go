package world

// Version is the aiagent release, shown next to the machine name on the web.
const Version = "1.32.37"

// version is the release this service is serving now: /me names it to a page
// as it loads, every hello of the live stream again, so a page left open
// across an upgrade loads itself again (web/app.js).
func (s *Service) version() string {
	if v := s.ver.Load(); v != nil {
		return *v
	}
	return Version
}

func (s *Service) setVersion(v string) { s.ver.Store(&v) }
