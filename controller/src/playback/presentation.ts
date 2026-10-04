import type {PlaybackState} from './types';

// Local reports reuse these immutable values. Compare their identity before
// making serialized copies; newly decoded Core snapshots keep the JSON check.
const changedJson = (a:unknown,b:unknown) => a!==b && JSON.stringify(a)!==JSON.stringify(b);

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
    changedJson(a.current?.track.metadata,b.current?.track.metadata) ||
    changedJson(a.output.quality,b.output.quality) ||
    changedJson(a.auto_dj,b.auto_dj);
}
