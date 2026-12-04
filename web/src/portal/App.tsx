import { ErrorBoundary, lazy, LocationProvider, Route, Router } from 'preact-iso';
import { Layout } from './components/Layout';
import { EmptyState } from './components/ui';
import { useTitle } from './data';
import { Catalog } from './routes/Catalog';
import { Genome } from './routes/Genome';
import { Network } from './routes/Network';

// The guides are loaded only when someone opens /docs.
const DocsIndex = lazy(() => import('./routes/Docs').then(m => m.DocsIndex));
const DocsGuide = lazy(() => import('./routes/Docs').then(m => m.DocsGuide));

function NotFound() {
  useTitle('Not found');
  return (
    <div class="page">
      <EmptyState title="This page does not exist.">
        <p>
          Browse the <a href="/genomes">genome catalog</a>, the <a href="/network">live network</a> or the <a href="/docs">guides</a>.
        </p>
      </EmptyState>
    </div>
  );
}

/** Only portal paths are client-routed; links to "/" load the landing page. */
export const PORTAL_SCOPE = /^\/(genomes|network|docs)(\/|\?|#|$)/;

export function App() {
  return (
    <LocationProvider scope={PORTAL_SCOPE}>
      <Layout>
        <ErrorBoundary>
          <Router onRouteChange={() => window.scrollTo(0, 0)}>
            <Route path="/genomes" component={Catalog} />
            <Route path="/genomes/:assembly" component={Genome} />
            <Route path="/network" component={Network} />
            <Route path="/docs" component={DocsIndex} />
            <Route path="/docs/:slug" component={DocsGuide} />
            <Route default component={NotFound} />
          </Router>
        </ErrorBoundary>
      </Layout>
    </LocationProvider>
  );
}
