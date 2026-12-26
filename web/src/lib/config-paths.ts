// SPDX-License-Identifier: BSD-2-Clause

/** The edit page of a target. A target can have the name "new", the path of the create page. */
export function configPath(name: string): string {
  return name === "new" ? "/config/new?target=new" : `/config/${encodeURIComponent(name)}`;
}
