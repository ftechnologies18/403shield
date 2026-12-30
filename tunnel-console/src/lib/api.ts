// lib/api.ts — N°313 — client API de la console (N°317 : 403Shield Console,
// ex MikTunnel — module backend /api/tunnel/*, hotspot-api). Appel DIRECT
// via NEXT_PUBLIC_API_BASE — le CORS du backend est contrôlé par la whitelist
// ALLOWED_ORIGIN (corsMiddleware, main.go — fail-closed P1 #16) :
// tunnel.ftci.fr y figure depuis N°316 (geste ops-cors-whitelist.yml) ; en
// développement, TUNNEL_DEV_API_PROXY=1 route /api vers localhost:4000.

export const API_BASE =
  process.env.NEXT_PUBLIC_API_BASE ?? "https://api.mikcloud.ftci.fr";

const TOKEN_KEY = "miktunnel_token"; // N°317 — clé historique conservée à
// l'identique : la renommer déconnecterait tous les clients existants.

export function getToken(): string | null {
  if (typeof window === "undefined") return null;
  return window.localStorage.getItem(TOKEN_KEY);
}

export function setToken(token: string) {
  window.localStorage.setItem(TOKEN_KEY, token);
}

export function clearToken() {
  window.localStorage.removeItem(TOKEN_KEY);
}

export class ApiError extends Error {
  status: number;
  /** N°316 — code machine du backend (ex. "order_pending_exists") quand
   * la réponse en transporte un (writeErrCode) — sinon vide. */
  code?: string;
  constructor(status: number, message: string, code?: string) {
    super(message);
    this.status = status;
    this.code = code;
  }
}

async function readError(res: Response): Promise<ApiError> {
  try {
    const data = await res.json();
    const msg = typeof data?.error === "string" && data.error ? data.error : `Erreur ${res.status}`;
    const code = typeof data?.code === "string" && data.code ? data.code : undefined;
    return new ApiError(res.status, msg, code);
  } catch {
    /* corps non JSON : message générique ci-dessous */
  }
  return new ApiError(res.status, `Erreur ${res.status}`);
}

/** apiFetch — POST JSON public (auth par code) ou GET authentifié (Bearer). */
export async function apiFetch<T>(
  path: string,
  opts: { method?: "GET" | "POST" | "PUT" | "DELETE"; body?: unknown; token?: string | null } = {}
): Promise<T> {
  const headers: Record<string, string> = { "Content-Type": "application/json" };
  if (opts.token) headers.Authorization = `Bearer ${opts.token}`;
  const res = await fetch(`${API_BASE}${path}`, {
    method: opts.method ?? "GET",
    headers,
    body: opts.body !== undefined ? JSON.stringify(opts.body) : undefined,
    cache: "no-store",
  });
  if (!res.ok) throw await readError(res);
  return (await res.json()) as T;
}

// ---------------------------------------------------------------------------
// Types du module tunnel (contrat handlers_tunnel.go — N°313)
// ---------------------------------------------------------------------------

export interface TunnelClientRef {
  id: string;
  email: string;
  createdAt?: string;
}

export interface VerifyResponse {
  token: string;
  client: TunnelClientRef;
}

export interface TunnelOrder {
  ref: string;
  plan: string;
  status: string;
  createdAt: string;
  expiresAt: string;
  /** N°314 — portfolio complet */
  months?: number;
  amountFcfa?: number;
  payMethod?: string;
  kind?: string;
  renewTargetRef?: string;
  renewable?: boolean;
  revealable?: boolean;
  /** N°315 — famille de formule ("b2c" | "pro") : la console propose les
   * BONNES formules de renouvellement et oriente les Pro vers /pro. */
  family?: string;
}

export interface MeResponse {
  client: { id: string; email: string; createdAt: string; updatedAt: string };
  orders: TunnelOrder[];
  devices?: number;
  scope: string;
}

export interface RevealResponse {
  ref: string;
  conf: string;
  ipv4?: string;
  plan?: string;
  months?: number;
  expiresAt?: string;
}

export interface RenewResponse {
  ref: string;
  targetRef: string;
  status: string;
  amountFcfa: number;
  payMethod: string;
  paymentUrl: string;
  online: boolean;
}

/** N°314 — re-livraison de la conf dans l'espace (POST authentifié). */
export async function tunnelReveal(
  ref: string,
  token: string,
): Promise<RevealResponse> {
  return apiFetch<RevealResponse>(`/api/tunnel/orders/${encodeURIComponent(ref)}/reveal`, {
    method: "POST",
    token,
  });
}

/** N°314 — renouvellement 1-clic (POST authentifié). */
export async function tunnelRenew(
  ref: string,
  token: string,
  body: { planId: string; payMethod: string; phone?: string },
): Promise<RenewResponse> {
  return apiFetch<RenewResponse>(`/api/tunnel/orders/${encodeURIComponent(ref)}/renew`, {
    method: "POST",
    token,
    body,
  });
}

// ---------------------------------------------------------------------------
// N°315 — ACCÈS PRO + LAN ÉTENDU (contrat handlers_tunnel_pro.go — design D-B1)
// ---------------------------------------------------------------------------

export interface ProPlan {
  id: string;
  label: string;
  periodLabel: string;
  months: number;
  baseFcfa: number;
}

export interface ProRouter {
  id: string;
  name: string;
  mode: string;
  online: boolean;
  wgState?: string;
  wgLan?: string;
  lanApplied?: boolean;
  lanDetect?: {
    state: string;
    lan?: string;
    iface?: string;
    valid?: boolean;
  };
  lanRuleState?: string;
}

export interface ProOrderRef {
  ref: string;
  plan: string;
  months: number;
  expiresAt: string;
  peerIpv4: string;
}

export interface ProStatusResponse {
  email: string;
  eligible: boolean;
  scope: string;
  account?: { id: string; name: string };
  routers: ProRouter[];
  proOrders: ProOrderRef[];
  anyActive: boolean;
  plans: ProPlan[];
}

export interface ProLanPollResponse {
  state: string;
  wgLan?: string;
  lanApplied?: boolean;
  agentOnline?: boolean;
  lan?: string;
  iface?: string;
  valid?: boolean;
  message?: string;
}

export interface ProLanApplyResponse {
  applied?: boolean;
  needPro?: boolean;
  queued?: boolean;
  lan?: string;
  peers?: string[];
  message?: string;
}

export interface ProOrderResponse {
  ref: string;
  status: string;
  amountFcfa: number;
  payMethod: string;
  paymentUrl: string;
  online: boolean;
  planId: string;
}

/** N°315 — statut Pro complet (éligibilité, routeurs, LAN, portefeuille). */
export async function tunnelProStatus(token: string): Promise<ProStatusResponse> {
  return apiFetch<ProStatusResponse>("/api/tunnel/pro", { token });
}

/** N°315 — enfile la détection LAN d'un routeur (lecture pure côté routeur). */
export async function tunnelProDetect(
  routerId: string,
  token: string,
): Promise<{ queued?: boolean; already?: boolean; lan?: string; message?: string }> {
  return apiFetch(`/api/tunnel/pro/detect`, { method: "POST", token, body: { routerId } });
}

/** N°315 — poll pur de la détection LAN (la console boucle pendant ≤ 45 s). */
export async function tunnelProLanPoll(
  routerId: string,
  token: string,
): Promise<ProLanPollResponse> {
  return apiFetch<ProLanPollResponse>(
    `/api/tunnel/pro/lan/${encodeURIComponent(routerId)}`,
    { token },
  );
}

/** N°315 — APPLICATION du LAN étendu (briques D-B1 : set-lan VM + règles
 * routeur + extension de la conf des peers Pro). */
export async function tunnelProLanApply(
  routerId: string,
  token: string,
): Promise<ProLanApplyResponse> {
  return apiFetch<ProLanApplyResponse>(
    `/api/tunnel/pro/lan/${encodeURIComponent(routerId)}`,
    { method: "POST", token },
  );
}

/** N°315 — commande Accès Pro (famille pro verrouillée, GeniusPay/manual). */
export async function tunnelProOrder(
  token: string,
  body: { planId: string; payMethod: string; phone?: string },
): Promise<ProOrderResponse> {
  return apiFetch<ProOrderResponse>("/api/tunnel/pro/order", {
    method: "POST",
    token,
    body,
  });
}

// ---------------------------------------------------------------------------
// N°342 — ACCÈS INVITÉ (contrat handlers_tunnel_guests.go) : confs invité
// expirables à périmètre minimal (AllowedIPs = hôte/32 + pin-holes ports),
// TTL 1-72 h, révocation immédiate, balayage 5 min côté backend.
// ---------------------------------------------------------------------------

export interface TunnelGuest {
  id: string;
  label: string;
  hostPeerId: string;
  hostLabel: string;
  hostIp: string;
  ports: string;
  ipv4: string;
  /** État DÉRIVÉ côté backend : "active" | "expired" | "revoked" | "error". */
  state: string;
  expiresAt: string;
  createdAt: string;
  errorMsg?: string;
}

export interface TunnelGuestHost {
  peerId: string;
  label: string;
  ipv4: string;
}

export interface TunnelGuestsResponse {
  guests: TunnelGuest[];
  activeCount: number;
  maxPerAccount: number;
  hosts: TunnelGuestHost[];
  ttlMinHours: number;
  ttlMaxHours: number;
}

export interface TunnelGuestCreateResponse {
  guest?: TunnelGuest;
}

export interface TunnelGuestRevealResponse {
  id: string;
  label: string;
  conf: string;
  ipv4: string;
  hostIp: string;
  ports: string;
  expiresAt: string;
}

/** N°342 — liste des invités + jauge du plafond + hôtes possibles. */
export async function tunnelGuests(token: string): Promise<TunnelGuestsResponse> {
  return apiFetch<TunnelGuestsResponse>("/api/tunnel/pro/guests", { token });
}

/** N°342 — création d'un invité (hôte = appareil Pro actif, ports, TTL). */
export async function tunnelGuestCreate(
  token: string,
  body: { label?: string; hostPeerId: string; ports: string; ttlHours: number },
): Promise<TunnelGuestCreateResponse> {
  return apiFetch<TunnelGuestCreateResponse>("/api/tunnel/pro/guests", {
    method: "POST",
    token,
    body,
  });
}

/** N°342 — re-livraison de la conf invité (QR/copie côté console). */
export async function tunnelGuestReveal(
  id: string,
  token: string,
): Promise<TunnelGuestRevealResponse> {
  return apiFetch<TunnelGuestRevealResponse>(
    `/api/tunnel/pro/guests/${encodeURIComponent(id)}/reveal`,
    { method: "POST", token },
  );
}

/** N°342 — révocation immédiate (le retrait VM suit, balayage en repli). */
export async function tunnelGuestRevoke(
  id: string,
  token: string,
): Promise<{ ok: boolean; state: string }> {
  return apiFetch<{ ok: boolean; state: string }>(
    `/api/tunnel/pro/guests/${encodeURIComponent(id)}/revoke`,
    { method: "POST", token },
  );
}

// ---------------------------------------------------------------------------
// N°316 — VENTE DIRECTE B2C déménagée dans CE foyer (ex mikcloud.ftci.fr/vpn,
// 301 permanent) : contrat /api/public/vpn/* (handlers_public_vpn.go — SANS
// auth, CORS ouvert). Doctrine N°301 préservée : UN seul canal B2C — il
// déménage, il ne se dédouble pas.
// ---------------------------------------------------------------------------

export interface PublicVpnOfferPlan {
  id: string;
  label: string;
  periodLabel: string;
  months: number;
  baseFcfa: number;
  waveFcfa?: number;
  cardFcfa?: number;
}

export interface PublicVpnOffers {
  enabled: boolean;
  onlinePayment?: boolean;
  plans: PublicVpnOfferPlan[];
}

export interface PublicVpnOrderCreated {
  ref: string;
  status: string;
  amountFcfa: number;
  payMethod: string;
  paymentUrl: string;
  online: boolean;
}

export interface PublicVpnOrderStatus {
  ref: string;
  status: string;
  months: number;
  planLabel?: string;
  periodLabel?: string;
  expiresAt?: string;
  email?: string;
  ipv4?: string;
}

/** N°316 — catalogue public de la vitrine (formules + montants par moyen). */
export async function fetchPublicVpnOffers(): Promise<PublicVpnOffers> {
  return apiFetch<PublicVpnOffers>("/api/public/vpn/offers");
}

/** N°316 — crée la commande pending et (paiement configuré) renvoie l'URL
 * GeniusPay ; sinon canal manuel (référence MCV- à régler). Honeypot website. */
export async function createPublicVpnOrder(body: {
  email: string;
  phone?: string;
  planId: string;
  payMethod: string;
  website?: string;
}): Promise<PublicVpnOrderCreated> {
  return apiFetch<PublicVpnOrderCreated>("/api/public/vpn/order", {
    method: "POST",
    body,
  });
}

/** N°316 — statut public minimal par référence (poll de retour de paiement ;
 * le GET finalise côté serveur si le webhook a déjà convergé). */
export async function fetchPublicVpnOrderStatus(ref: string): Promise<PublicVpnOrderStatus> {
  return apiFetch<PublicVpnOrderStatus>(
    `/api/public/vpn/order/${encodeURIComponent(ref)}`,
  );
}

/** N°316 — re-livraison SELF-SERVICE de la conf par e-mail (appariement
 * strict e-mail + référence — réponse générique, anti-énumération). */
export async function recoverPublicVpnConf(
  email: string,
  ref: string,
): Promise<{ ok: boolean; message: string }> {
  return apiFetch<{ ok: boolean; message: string }>("/api/public/vpn/recover", {
    method: "POST",
    body: { email, ref },
  });
}

// ---------------------------------------------------------------------------
// Types du bouclier DNS (contrat handlers_dnsshield.go — N°339/343/345)
// ---------------------------------------------------------------------------

/** N°339 — couvre-feu d'un profil (spec FamilyGuard N°82 réutilisée telle
 * quelle côté backend ; jours = 7 bits "1111110" lundi→dimanche). */
export interface DnsCurfew {
  enabled: boolean;
  start?: string;
  end?: string;
  days?: string;
}

/** N°339/345 — ligne profil telle que servie par /api/dnsshield/me : les
 * clés d'installation (setupUrl DoH, dotHostname Android, appleDoh/DotUrl)
 * sont posées par le backend depuis l'URL de la requête. */
export interface DnsProfile {
  id: string;
  publicId: string;
  name: string;
  level: "off" | "threats" | "family";
  blockRules: string;
  allowRules: string;
  curfew: DnsCurfew;
  status: string;
  createdAt: string;
  updatedAt: string;
  setupUrl?: string;
  dotHostname?: string;
  appleDohUrl?: string;
  appleDotUrl?: string;
}

/** N°345/346 — bloc setup de /me : les formats d'installation ({publicId} à
 * remplacer) + l'état RÉEL des serveurs DoT/UDP53 (dotEnabled/udp53Enabled
 * ne sont vrais que si l'écoute est effective — doctrine « aucun faux
 * chiffre ») + l'IP du résolveur à poser sur la box (vide tant qu'inconnue). */
export interface DnsSetup {
  doh: string;
  dotHost: string;
  appleDoh: string;
  appleDot: string;
  dotZone: string;
  dotEnabled: boolean;
  /** N°346 — jalon maison : état réel du résolveur UDP/53. */
  udp53Enabled: boolean;
  /** N°346 — l'IP publique du résolveur (à poser en DNS 1 sur la box). */
  resolverIp: string;
  /** N°346 — la zone (sonde probe-<token> + documentation). */
  resolverHost: string;
}

export interface DnsMeResponse {
  email: string;
  profiles: DnsProfile[];
  threats: { domains: number; updatedAt: string };
  /** N°347 — bornes EFFECTIVES du compte : 25/600 si l'abonnement TOURACO
   * est actif, 10/200 sinon (résolu par e-mail côté serveur, sous le
   * verrou — la console affiche ces valeurs, jamais de bornes en dur). */
  limits: { maxProfiles: number; maxRules: number };
  /** N°347 — l'abonnement DNS « TOURACO » : entitlement effectif (la plus
   * lointaine échéance provisionnée non échue) + les commandes actives du
   * compte, cibles du renouvellement 1-clic. */
  subscription: DnsSubscription;
  setupUrlFormat: string;
  setup: DnsSetup;
}

// ---------------------------------------------------------------------------
// N°346 — liaisons « toute la maison » (résolveur UDP/53)
// ---------------------------------------------------------------------------

/** N°346 — une liaison IP publique de logement → profil (jointure profil
 * côté backend : profileName pour l'affichage). lastQueryAt/queryCount
 * sont des agrégats différés (≤ 60 s) — la santé de la maison, jamais un
 * journal des domaines consultés. */
export interface DnsHomeBinding {
  id: string;
  ip: string;
  label: string;
  profileId: string;
  profileName: string;
  lastQueryAt: string;
  queryCount: number;
  createdAt: string;
  updatedAt: string;
}

export interface DnsHomeResponse {
  /** L'IP de la requête en cours (celle de la box si le client est chez lui). */
  myIp: string;
  resolverIp: string;
  resolverHost: string;
  udp53Enabled: boolean;
  bindings: DnsHomeBinding[];
  limits: { maxBindings: number };
}

/** N°346 — sonde de ligne : le jeton éphémère + le nom à interroger depuis
 * un appareil DU logement (15 min de validité). */
export interface DnsProbeResponse {
  token: string;
  name: string;
  expiresAt: string;
  resolverIp: string;
}

/** N°346 — statut de la sonde : pending (rien reçu), received (la ligne
 * est propre — ip = l'IP source révélée), ou 404 (inconnue/expirée). */
export interface DnsProbeStatusResponse {
  status: "pending" | "received";
  expiresAt: string;
  ip?: string;
  at?: string;
  bound?: boolean;
  mine?: boolean;
}

/** N°346 — liaisons + IP de la requête + état réel du résolveur maison. */
export async function dnsHomeList(token: string): Promise<DnsHomeResponse> {
  return apiFetch<DnsHomeResponse>("/api/dnsshield/home", { token });
}

/** N°346 — lie une IP de logement à un profil (ip facultative : défaut =
 * l'IP de la requête — le client est chez lui). */
export async function dnsHomeClaim(
  token: string,
  profileId: string,
  label: string,
  ip?: string,
): Promise<DnsHomeBinding> {
  return apiFetch<DnsHomeBinding>("/api/dnsshield/home", {
    method: "POST",
    token,
    body: { profileId, label, ip: ip || undefined },
  });
}

/** N°346 — détache un logement (la box retombe sur le DNS du FAI). */
export async function dnsHomeDelete(
  token: string,
  id: string,
): Promise<{ deleted: boolean }> {
  return apiFetch<{ deleted: boolean }>(`/api/dnsshield/home/${encodeURIComponent(id)}`, {
    method: "DELETE",
    token,
  });
}

/** N°346 — génère une sonde de ligne (détection du détournement FAI du
 * port 53 + révélation de l'IP réelle de la box). */
export async function dnsHomeProbeCreate(token: string): Promise<DnsProbeResponse> {
  return apiFetch<DnsProbeResponse>("/api/dnsshield/home/probe", {
    method: "POST",
    token,
    body: {},
  });
}

/** N°346 — le statut de la sonde (poll). */
export async function dnsHomeProbeStatus(
  token: string,
  probeToken: string,
): Promise<DnsProbeStatusResponse> {
  return apiFetch<DnsProbeStatusResponse>(
    `/api/dnsshield/home/probe/${encodeURIComponent(probeToken)}`,
    { token },
  );
}

export interface DnsEventsResponse {
  events: { domain: string; action: string; at: string }[];
}

/** Corps de création/mise à jour d'un profil (PUT = remplacement des champs
 * optionnels — miroir du contrat backend N°339). */
export interface DnsProfilePayload {
  name: string;
  level: "off" | "threats" | "family";
  blockRules?: string;
  allowRules?: string;
  curfew?: { enabled: boolean; start?: string; end?: string; days?: string } | null;
}

/** N°339 — profils + agrégat de menaces + bornes du compte. */
export async function dnsMe(token: string): Promise<DnsMeResponse> {
  return apiFetch<DnsMeResponse>("/api/dnsshield/me", { token });
}

// ---------------------------------------------------------------------------
// N°347 — ABONNEMENT DNS « TOURACO » (contrat handlers_dnsshield.go /
// handlers_public_dns.go) : le bloc subscription du /me, le renouvellement
// 1-clic authentifié et le catalogue/statut PUBLIC de la vitrine (le service
// DNS porte le nom de l'oiseau guetteur africain — TOURACO).
// ---------------------------------------------------------------------------

/** N°347 — une commande provisionnée NON échue de CE compte (cible du
 * renouvellement 1-clic ; planId/planLabel/periodLabel posés quand la
 * formule est résolue côté backend). */
export interface DnsSubscriptionOrder {
  ref: string;
  months: number;
  expiresAt: string;
  kind: string;
  createdAt: string;
  planId?: string;
  planLabel?: string;
  periodLabel?: string;
}

/** N°347 — le bloc subscription de /api/dnsshield/me : active=true dès
 * qu'un droit provisionné couvre maintenant ; expiresAt = la plus lointaine
 * échéance (vide si inactif) ; orders = les commandes actives du compte. */
export interface DnsSubscription {
  active: boolean;
  expiresAt: string;
  orders: DnsSubscriptionOrder[];
}

/** N°347 — réponse du renouvellement 1-clic : commande pending créée +
 * paiement (online=true et paymentUrl non vide → GeniusPay ; sinon canal
 * manual — la référence est à régler, la plateforme confirme). */
export interface DnsRenewResponse {
  ref: string;
  status: string;
  amountFcfa: number;
  payMethod: string;
  paymentUrl: string;
  online: boolean;
}

/** N°347 — renouvellement 1-clic de l'abonnement TOURACO (JWT tunnel, quota
 * tunnelAction ; corps {planId, payMethod, phone?, website?} — le champ
 * website est le honeypot, rempli = robot → succès factice côté backend). */
export async function tunnelDnsRenew(
  ref: string,
  token: string,
  body: { planId: string; payMethod: string; phone?: string; website?: string },
): Promise<DnsRenewResponse> {
  return apiFetch<DnsRenewResponse>(
    `/api/tunnel/dns/orders/${encodeURIComponent(ref)}/renew`,
    { method: "POST", token, body },
  );
}

/** N°347 — une formule du catalogue public : montants PAR MOYEN (frais
 * répercutés côté backend — la formule annuelle fait environ 2 mois offerts). */
export interface PublicDnsOfferPlan {
  id: string;
  label: string;
  periodLabel: string;
  months: number;
  baseFcfa: number;
  cardFcfa?: number;
  waveFcfa?: number;
}

/** N°347 — catalogue de la vitrine DNS (SANS auth — même base API) :
 * enabled=false quand la vente n'est pas ouverte (rien ne fuite). */
export interface PublicDnsOffers {
  enabled: boolean;
  onlinePayment?: boolean;
  plans: PublicDnsOfferPlan[];
}

/** N°347 — statut public MINIMAL d'une commande DNS par référence (poll de
 * retour GeniusPay — le GET finalise côté serveur si le webhook a déjà
 * convergé ; jamais d'e-mail dans la réponse). */
export interface PublicDnsOrderStatus {
  ref: string;
  status: string;
  months: number;
  planLabel?: string;
  periodLabel?: string;
  expiresAt?: string;
}

/** N°347 — catalogue public des formules TOURACO (SANS auth, cacheable). */
export async function fetchPublicDnsOffers(): Promise<PublicDnsOffers> {
  return apiFetch<PublicDnsOffers>("/api/public/dns/offers");
}

/** N°347 — statut public d'une commande DNS (miroir du canal VPN N°316 —
 * réutilisé par la console pour le bandeau de retour de paiement). */
export async function fetchPublicDnsOrderStatus(ref: string): Promise<PublicDnsOrderStatus> {
  return apiFetch<PublicDnsOrderStatus>(
    `/api/public/dns/order/${encodeURIComponent(ref)}`,
  );
}

export async function dnsProfileCreate(
  token: string,
  payload: DnsProfilePayload,
): Promise<DnsProfile> {
  return apiFetch<DnsProfile>("/api/dnsshield/profiles", {
    method: "POST",
    token,
    body: payload,
  });
}

export async function dnsProfileUpdate(
  token: string,
  id: string,
  payload: DnsProfilePayload,
): Promise<DnsProfile> {
  return apiFetch<DnsProfile>(`/api/dnsshield/profiles/${encodeURIComponent(id)}`, {
    method: "PUT",
    token,
    body: payload,
  });
}

export async function dnsProfileDelete(
  token: string,
  id: string,
): Promise<{ deleted: boolean }> {
  return apiFetch<{ deleted: boolean }>(`/api/dnsshield/profiles/${encodeURIComponent(id)}`, {
    method: "DELETE",
    token,
  });
}

/** N°363 — suspendre (« blocked ») ou réactiver (« active ») un profil : un
 * appareil perdu cesse d'être filtré SANS perdre règles, journal ni liaisons. */
export async function dnsProfileStatus(
  token: string,
  id: string,
  status: "active" | "blocked",
): Promise<{ id: string; status: string }> {
  return apiFetch<{ id: string; status: string }>(
    `/api/dnsshield/profiles/${encodeURIComponent(id)}/status`,
    { method: "POST", token, body: { status } },
  );
}

/** N°363 — le rapport agrégé d'un profil (7, 30 ou 90 jours). */
export interface DnsReport {
  profileId: string;
  name: string;
  level: string;
  status: string;
  days: number;
  total: number;
  byAction: Record<string, number>;
  topDomains: { domain: string; count: number }[];
  perDay: { day: string; count: number }[];
  generatedAt: string;
}

export async function dnsProfileReport(
  token: string,
  id: string,
  days: 7 | 30 | 90 = 30,
): Promise<DnsReport> {
  return apiFetch<DnsReport>(
    `/api/dnsshield/profiles/${encodeURIComponent(id)}/report?days=${days}`,
    { token },
  );
}

/** N°339 — les 100 derniers blocages du profil (rapport d'activité). */
export async function dnsProfileEvents(
  token: string,
  id: string,
): Promise<DnsEventsResponse> {
  return apiFetch<DnsEventsResponse>(
    `/api/dnsshield/profiles/${encodeURIComponent(id)}/events`,
    { token },
  );
}

