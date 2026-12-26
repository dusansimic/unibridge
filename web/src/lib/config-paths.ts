// SPDX-License-Identifier: BSD-2-Clause

/** The page of the connection to the UniFi controller. */
export const CONTROLLER_PATH = "/config/controller";

/**
 * The edit page of a target. A target can have the name of another page below /config ("new",
 * "controller").
 */
export function configPath(name: string): string {
  return name === "new" || name === "controller"
    ? `/config/new?target=${name}`
    : `/config/${encodeURIComponent(name)}`;
}
