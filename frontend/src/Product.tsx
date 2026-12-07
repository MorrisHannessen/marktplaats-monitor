import { Deals } from './Deals';
import { bestPick, explanation, pricing, verdict, type Snapshots } from './Overview';
import { useT } from './i18n';
import { useFormat } from './i18n/format';
import type { API, Watch } from './types';

// One product's own page, opened from its card on Producten or from Alle deals
// on the dashboard (.impeccable/mockups/product-deals-schets.html): what its
// best price is worth, then every deal it found. Bewerken sits in the heading.
export function ProductPage({ api, watch, snapshots, online, view = 'saved' }: { api: API; watch: Watch; snapshots: Snapshots; online: boolean; view?: 'saved' | 'all' }) {
  const t = useT().overview, format = useFormat();
  const best = bestPick(snapshots.of(watch)?.data);
  const target = watch.config.notifications.max_price_eur;
  return <div className="product-page">
    {best && <div className="overview-insight"><p className="overview-verdict">{verdict(pricing(best), target, t)}</p><p className="overview-explain">{explanation(pricing(best), target, t, format)}</p></div>}
    <Deals key={`${watch.id}:${view}`} api={api} watchID={watch.id} revision={watch.revision} lastSuccess={watch.status.last_success_ms} dirty={false} online={online} view={view} />
  </div>;
}
