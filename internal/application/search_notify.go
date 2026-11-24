package application

import (
	"context"
	"sync"
)

// SearchNotifier tells search engines about the pages of an application
// after a successful deployment. It reports through report and never fails
// the deployment.
type SearchNotifier interface {
	// Deployed receives the hosts the deployment published as indexable:
	// a host marked while it ran still answers noindex until the next one.
	Deployed(ctx context.Context, applicationID string, indexed map[string]bool, report func(string))
	// IndexedHosts are the hosts the operator marked for search engines;
	// every other route of the application answers noindex.
	IndexedHosts(ctx context.Context, applicationID string) map[string]bool
}

// SetSearchNotifier installs the notifier; nil notifies nobody.
func (d *Deployer) SetSearchNotifier(notifier SearchNotifier) { d.search = notifier }

// notifySearchEngines runs once the deployment, hooks included, succeeded.
// Previews are never announced: they are temporary addresses.
func (d *Deployer) notifySearchEngines(ctx context.Context, deployment Deployment, log *deployLog) {
	if d.search == nil || deployment.Trigger == TriggerPreview {
		return
	}
	indexed, _ := d.published.of(deployment.ID)
	d.search.Deployed(ctx, deployment.ApplicationID, indexed, func(message string) { log.Info("%s", message) })
}

// indexedFor returns how the jobs of a deployment read the indexable hosts:
// once, when the first job renders its routes, so every server of a rollout
// and the notification at the end agree on the same hosts.
func (d *Deployer) indexedFor(deployment Deployment) func(ctx context.Context) map[string]bool {
	return func(ctx context.Context) map[string]bool {
		return d.published.take(deployment.ID, func() map[string]bool {
			if d.search == nil {
				return nil
			}
			return d.search.IndexedHosts(ctx, deployment.ApplicationID)
		})
	}
}

// indexedHosts returns the hosts a job renders as indexable; a preview job
// has no reader, so all its routes answer noindex.
func (j *job) indexedHosts(ctx context.Context) map[string]bool {
	if j.indexed == nil {
		return nil
	}
	return j.indexed(ctx)
}

// publishedHosts keeps the indexable hosts of each running deployment.
type publishedHosts struct {
	mu           sync.Mutex
	byDeployment map[string]map[string]bool
}

// take returns the hosts of a deployment, reading them the first time.
func (p *publishedHosts) take(deploymentID string, read func() map[string]bool) map[string]bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if hosts, found := p.byDeployment[deploymentID]; found {
		return hosts
	}
	if p.byDeployment == nil {
		p.byDeployment = map[string]map[string]bool{}
	}
	hosts := read()
	if hosts == nil {
		hosts = map[string]bool{}
	}
	p.byDeployment[deploymentID] = hosts
	return hosts
}

// of returns the hosts a deployment rendered; none when it rendered no route.
func (p *publishedHosts) of(deploymentID string) (map[string]bool, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	hosts, found := p.byDeployment[deploymentID]
	return hosts, found
}

// forget drops a finished deployment.
func (p *publishedHosts) forget(deploymentID string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.byDeployment, deploymentID)
}
