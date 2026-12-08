// Wire fields and routes retain legacy item/items names for existing clients and exports.
export type Thread = {
  id: string;
  number: number;
  project_id: string;
  version: number;
  content_version: number;
  title: string;
  description: string;
  acceptance: string;
  status: string;
  priority: string;
  assignee: string;
  labels: string[];
  collections: string[];
  archived: boolean;
  deleted: boolean;
  order?: string[];
  updated_at: number;
};
export type Collection = {
  id: string;
  project_id: string;
  version: number;
  name: string;
  description: string;
  deleted: boolean;
  order?: string[];
};
export type SavedView = {
  id: string;
  project_id: string;
  owner_id: string;
  version: number;
  schema_version: number;
  name: string;
  type: string;
  collections: string[] | null;
  search: string;
  assignee: string;
  priority: string;
  order: string[] | null;
  group_by?: string;
  sort_by?: string;
  descending?: boolean;
  columns?: string[];
  deleted?: boolean;
};
export type BoardThread = Omit<Thread, "labels" | "collections"> & {
  labels?: string[] | null;
  collections?: string[] | null;
};
export type Board = {
  items: BoardThread[];
  collections: Collection[];
  views: SavedView[];
  can_edit: boolean;
};
