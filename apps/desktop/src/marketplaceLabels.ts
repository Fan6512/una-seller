export const SITE_NAMES: Readonly<Record<string, string>> = {
  MLB: "巴西",
  MLM: "墨西哥",
  MLA: "阿根廷",
  MLC: "智利",
  MCO: "哥伦比亚",
  MPE: "秘鲁",
};

// Source-platform labels use the same regional names, with a site suffix.
// US is an Amazon source site, not a Mercado Libre sales site.
export function sourceSiteLabel(site: string): string {
  if (site === "US") return "美国站";
  return Object.hasOwn(SITE_NAMES, site) ? SITE_NAMES[site] + "站" : site;
}

export function logisticLabel(value?: string | null): string {
  if (value === "remote") return "自发货";
  if (value === "fulfillment" || value === "fulfilment") return "海外仓";
  return value || "—";
}

export function marketplaceSiteLabel(site: string): string {
  return Object.hasOwn(SITE_NAMES, site) ? SITE_NAMES[site] : site;
}

export function marketplaceScopeLabel(site: string, logistic?: string | null): string {
  const siteName = marketplaceSiteLabel(site) || "站点未确认";
  return siteName + " · " + logisticLabel(logistic);
}

export function siteName(platform: string, site: string) {
  const brand = platform === "mercadolibre" ? "Mercado Libre" : platform === "amazon" ? "Amazon" : platform;
  return brand + " · " + sourceSiteLabel(site);
}
