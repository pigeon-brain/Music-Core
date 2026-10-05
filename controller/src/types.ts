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
  kind?: 'folder' | 'navidrome';
  id: string;
  name: string;
  status: string;
  path: string | null;
  last_scan: string | null;
  scan_report: Record<string, unknown>;
};
export type ScanJob = {
  id: string;
  library_id: string;
  status: "queued" | "running" | "complete" | "partial" | "failed" | "interrupted";
  progress: { stage?: string; files_seen?: number; files_read?: number; bytes_read?: number; unchanged?: number };
  error: string | null;
};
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
