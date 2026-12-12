export type ArtistRole = 'primary' | 'featured' | 'album' | 'composer' | 'lyricist' | 'remixer' | 'conductor';
export const artistRoleNames:Record<ArtistRole,string>={primary:'곡 아티스트',featured:'피처링',album:'앨범 아티스트',composer:'작곡',lyricist:'작사',remixer:'리믹스',conductor:'지휘'};

export type Rule = {
  kind: "all" | "any" | "not" | "condition";
  children?: Rule[];
  field?: string;
  op?: string;
  value?: string | number | boolean | null;
};
export type Track = {
  id: string;
  release_id?: string;
  provider_id?: string;
  library_id: string;
  path: string;
  available: boolean;
  metadata: Record<string, unknown>;
  user_tags: Record<string, string[]>;
  user_tags_version: number;
};
export type Playlist = {
  id: string;
  name: string;
  kind: "SMART" | "STATIC";
  rule: Rule | null;
  entries: string[];
  sort_by: string;
  limit: number;
  version: number;
};
export type Library = {
  auto_scan?: {status:'disabled'|'ready'|'waiting'|'paused'|'active';consecutive_failures:number;failure_limit:number;reason?:string;next_at?:string|null};
  kind?: 'folder' | 'navidrome';
  id: string;
  name: string;
  status: string;
  path: string | null;
  last_scan: string | null;
  last_successful_scan?: string | null;
  scan_report: Record<string, unknown>;
};
export type ScanJob = {
  operation?: {kind:'full'|'folder'|'verify_contents'|'root_verify'|'root_apply';folder_path?:string};
  retry?: {eligible:boolean;reason?:string};
  retry_of?:string|null;
  retry_job_id?:string|null;
  failure?: {code:string} | null;
  id: string;
  library_id: string;
  status: "queued" | "running" | "complete" | "partial" | "failed" | "interrupted";
  progress: {
    stage?: string; error_count?: number; files_seen?: number; files_read?: number; bytes_read?: number; unchanged?: number; message?: string;
    recovery?: 'verify' | 'apply'; eligible?: boolean; applied?: boolean; verify_contents?: boolean; folder_path?: string; root_identity_verified?: boolean;
    total?: number; matched?: number; missing?: number; mismatched?: number; follow_up_scan_id?:string;
  };
  error: string | null;
};
export type ScanSettings = {interval_seconds:number;scan_on_startup:boolean;schedule_error:string|null};
export const display = (v: unknown) =>
  Array.isArray(v) ? v.join(" · ") : v == null ? "—" : String(v);
export const duration = (v: unknown) =>
  typeof v === "number"
    ? `${Math.floor(v / 60)}:${String(Math.floor(v % 60)).padStart(2, "0")}`
    : "—";
export const condition = (): Rule => ({
  kind: "condition",
  field: "genre",
  op: "contains",
  value: "",
});
export const defaultRule = (): Rule => ({
  kind: "all",
  children: [condition()],
});
