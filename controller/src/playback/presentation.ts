import type {PlaybackState} from './types';

/** Position/lease reports belong to the small playback clock, not the catalog. */
export function presentationChanged(a: PlaybackState | null, b: PlaybackState) {
  if (!a) return true;
  return a.id!==b.id || a.name!==b.name || a.queue!==b.queue || a.queue_count!==b.queue_count ||
    a.current_entry_id!==b.current_entry_id || a.playback_id!==b.playback_id ||
    a.transport_revision!==b.transport_revision || a.seek_revision!==b.seek_revision ||
    a.desired_state!==b.desired_state || a.observed_state!==b.observed_state ||
    (a.position!==b.position&&b.observed_state!=='playing') ||
    a.reported_error!==b.reported_error || a.repeat_mode!==b.repeat_mode || a.shuffled!==b.shuffled ||
    a.output.connected!==b.output.connected || a.output.id!==b.output.id || a.output.label!==b.output.label ||
    a.output.quality?.version!==b.output.quality?.version ||
    JSON.stringify(a.current?.track.metadata)!==JSON.stringify(b.current?.track.metadata) ||
    JSON.stringify(a.output.quality)!==JSON.stringify(b.output.quality) ||
    JSON.stringify(a.auto_dj)!==JSON.stringify(b.auto_dj);
}
