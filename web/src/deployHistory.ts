export function nextDeployCursor(page: readonly { id: number }[], limit: number): number | undefined {
  return page.length === limit ? page.at(-1)?.id : undefined;
}

export function mergeDeploys<T extends { id: number }>(latest: readonly T[], loaded: readonly T[]): T[] {
  const rows = new Map(loaded.map((deploy) => [deploy.id, deploy]));
  for (const deploy of latest) rows.set(deploy.id, deploy);
  return [...rows.values()].sort((a, b) => b.id - a.id);
}
