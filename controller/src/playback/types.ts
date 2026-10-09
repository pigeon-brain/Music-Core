import type { createCoreApi } from '../api/client';
import type {QualityState} from './streamQuality';

export type Api = ReturnType<typeof createCoreApi>;
export type QueueSource = { asset_ids: string[] } | { playlist_id: string; expected_playlist_version?: number }
  | {catalog_query: {query?:string;sort_by?:string;descending?:boolean;rule?:import('../types').Rule|null;release_id?:string;artist_id?:string;artist_name?:string}}
  | {collection: {kind: 'album'; id: string; expected_revision: string}}
  | {catalog: {kind: 'library'} | {kind: 'album'; album_id: string} | {kind: 'artist'; artist: string} | {kind: 'artist'; artist_id: string}};
export type QueueEntry = {
  id: string;
  asset_id: string;
  provider_id?: string;
  origin: { kind: string; playlist_name?: string; playlist_version?: number; reason?: string; recipe_name?: string; evaluated_at: string };
  track: { id: string; library_id: string; metadata: Record<string, unknown>; available: boolean };
};
export type PlaybackState = {
  prepared_transitions?: boolean;
  device_offline?: boolean;
  id: string; name: string; version: number;
  repeat_mode: 'off' | 'all' | 'one'; shuffled: boolean;
  auto_dj?: {enabled:boolean;recipe_id?:string;recipe_name?:string;recipe_version?:number;target?:number;low_water?:number;message?:string;added?:number;
    sonic_seed_mode?:'fixed'|'current'|'queue_tail';last_seed?:{asset_id:string;title:unknown}|null;
    distribution?:{since:string;added:number;sources:{name:string;weight:number;added:number}[]}}|null;
  queue: QueueEntry[] | null; queue_count: number; queue_version?: number;
  current: QueueEntry | null; current_entry_id: string | null; playback_id: string;
  transport_revision: number; seek_revision: number;
  desired_state: 'playing' | 'paused' | 'stopped'; desired_position: number;
  observed_state: 'offline' | 'pending' | 'loading' | 'playing' | 'paused' | 'stopped' | 'ended' | 'blocked' | 'error';
  position: number; reported_at: number | null; reported_sequence: number; reported_error: string | null;
  output: { id: string | null; label: string | null; generation: number; connected: boolean; expires_at: number | null; quality?:QualityState };
  server_time: number; updated_at: string;
};
export type SessionSummary = { id: string; name: string; version: number };
export type Receipt = { command_id: string; action: string; applied_version: number; output_generation?: number };
export type CommandResult = { session: PlaybackState; receipt: Receipt; duplicate: boolean };
export type ClaimResult = CommandResult & { lease_token: string | null; lease_seconds: number };
export type ReportResult = { session: PlaybackState; accepted: boolean; lease_seconds: number };
export type Action = 'replace' | 'append' | 'insert_next' | 'move' | 'remove' | 'clear' | 'select' |
  'play' | 'pause' | 'stop' | 'next' | 'previous' | 'seek' | 'release_output' | 'repeat' | 'shuffle';
export type ActionValues = { source?: QueueSource; entry_id?: string; before_entry_id?: string | null; position?: number; start_index?: number; start_asset_id?:string; repeat_mode?: 'off' | 'all' | 'one'; shuffled?: boolean; random_start?: boolean; play_when_ready?: boolean };

export function mergeState(previous: PlaybackState | null, incoming: PlaybackState): PlaybackState {
  if (!previous || previous.id !== incoming.id) return incoming;
  if (incoming.version < previous.version || (incoming.version === previous.version && incoming.server_time < previous.server_time)) return previous;
  const reusable = incoming.queue_version === undefined || previous.queue_version === incoming.queue_version;
  return { ...incoming, queue: incoming.queue ?? (reusable ? previous.queue : null) };
}

/** Only claim a queue version when the complete queue is actually held. Old Core ignores this query. */
export function queueHint(state: PlaybackState): string {
  return state.queue !== null && Number.isSafeInteger(state.queue_version) && state.queue_version! > 0
    ? `known_queue_version=${state.queue_version}` : '';
}

export const stateLabel: Record<PlaybackState['observed_state'], string> = {
  offline: '출력 연결 안 됨', pending: '기기 응답 대기', loading: '음악 불러오는 중',
  playing: '재생 중', paused: '일시정지', stopped: '정지', ended: '재생 끝',
  blocked: '기기에서 재생 허용 필요', error: '재생 오류',
};
