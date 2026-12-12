import {isActiveScan} from './libraryStatus';
import type {Api} from './playback/types';
import type {ScanJob,ScanSettings} from './types';

export function startLibraryScanMonitor(
  api: Api,
  publish: (jobs: ScanJob[], settings?: ScanSettings) => void,
  refreshCatalog: (signal: AbortSignal) => Promise<void>,
  reportError: (error: unknown) => void,
) {
  const controller = new AbortController();
  const {signal} = controller;
  let known = new Map<string, ScanJob['status']>();
  let active = false;
  let refreshPending = false;
  let polling = false;
  let pollSoon = false;
  let timer: ReturnType<typeof setTimeout> | undefined;

  function schedule(delay: number) {
    clearTimeout(timer);
    timer = setTimeout(poll, delay);
  }

  async function poll() {
    polling = true;
    try {
      const [jobReply, settingsReply] = await Promise.allSettled([
        api<ScanJob[]>('/scans', 'GET', undefined, {signal}),
        api<ScanSettings>('/scan-settings', 'GET', undefined, {signal}),
      ]);
      // A scan submitted during this request may be missing from the reply.
      if (signal.aborted || pollSoon) return;
      if (jobReply.status === 'rejected') throw jobReply.reason;
      const jobs = jobReply.value;

      active = jobs.some(isActiveScan);
      // Also reconcile the first snapshot, which may be newer than the catalog
      // loaded during startup. Repeated terminal jobs need no catalog refresh.
      refreshPending ||= jobs.some(job => !isActiveScan(job) && known.get(job.id) !== job.status);
      known = new Map(jobs.map(job => [job.id, job.status]));
      publish(jobs, settingsReply.status === 'fulfilled' ? settingsReply.value : undefined);
      if (refreshPending) {
        await refreshCatalog(signal);
        refreshPending = false;
      }
      if (settingsReply.status === 'rejected') throw settingsReply.reason;
    } catch (error) {
      if (!signal.aborted) reportError(error);
    } finally {
      polling = false;
      if (!signal.aborted) {
        const delay = pollSoon ? 100 : active || refreshPending ? 5000 : 60000;
        pollSoon = false;
        schedule(delay);
      }
    }
  }

  void poll();
  return {
    kick() {
      if (signal.aborted) return;
      if (polling) pollSoon = true;
      else schedule(100);
    },
    stop() {
      controller.abort();
      clearTimeout(timer);
    },
  };
}
