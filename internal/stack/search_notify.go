package stack

import "context"

// SearchNotifier tells search engines about the pages of a stack after a
// successful deployment. It reports through report and never fails it.
type SearchNotifier interface {
	// Deployed receives the hosts the deployment published as indexable:
	// a host marked while it ran still answers noindex until the next one.
	Deployed(ctx context.Context, stackID string, indexed map[string]bool, report func(string))
	// IndexedHosts are the hosts the operator marked for search engines;
	// every other route of the stack answers noindex.
	IndexedHosts(ctx context.Context, stackID string) map[string]bool
}

// SetSearchNotifier installs the notifier; nil notifies nobody.
func (s *Service) SetSearchNotifier(notifier SearchNotifier) { s.search = notifier }

// notifySearchEngines runs after a deployment of any origin succeeded; stop
// and restart never reach it.
func (s *Service) notifySearchEngines(ctx context.Context, run *stackRun) {
	if s.search != nil {
		s.search.Deployed(ctx, run.stack.ID, run.stack.indexedHosts, run.operation.Append)
	}
}
