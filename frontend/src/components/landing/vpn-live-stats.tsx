"use client";

// vpn-live-stats.tsx — N°370 — LA TRANSPARENCE VIVANTE de la vitrine /vpn
// (miroir strict de dns-live-stats N°369) : les compteurs RÉELS du tunnel
// WireGuard (source : /api/public/vpn/stats — peers réellement embarqués
// sur le wg0 par wg-mini, fraîcheur des handshakes photo du worker Rust,
// registre cloud — doctrine « aucun faux chiffre » : jamais un nombre de
// marketing).
//
// La donnée signature : la CICATRISATION. Depuis N°370, un peer du
// registre absent du wg0 (migration de VM, remplacement matériel) est
// réembarqué automatiquement par sa conf stockée — « l'accès ne se perd
// pas parce qu'une VM a changé » est une promesse VÉRIFIABLE ici.
//
// Tolérant par design : stats injoignables → le bloc se retire sans erreur
// visible (la vitrine ne dépend JAMAIS d'un service auxiliaire).

import { useEffect, useState } from "react";
import { Activity, Globe2, Router, ShieldCheck, Signal } from "lucide-react";
import { Reveal } from "@/components/landing/reveal";

type VpnStats = {
  live: boolean;
  endpoint: string;
  serverPubFp: string;
  peersOnVm: number;
  handshakes1h: number;
  handshakes24h: number;
  activePeers: number;
  activeGuests: number;
  routerTunnels: number;
  stateObservedAt: string;
  generatedAt: string;
};

export function VpnLiveStats({ apiBase }: { apiBase: string }) {
  const [stats, setStats] = useState<VpnStats | null>(null);
  const [ok, setOk] = useState(false);

  useEffect(() => {
    let live = true;
    fetch(`${apiBase}/api/public/vpn/stats`, { headers: { Accept: "application/json" } })
      .then((r) => (r.ok ? r.json() : Promise.reject(new Error("statut " + r.status))))
      .then((d: VpnStats) => {
        if (live) {
          setStats(d);
          setOk(true);
        }
      })
      .catch(() => {
        if (live) setOk(false);
      });
    return () => {
      live = false;
    };
  }, [apiBase]);

  if (!ok || !stats) return null; // silencieux : la vitrine ne dépend jamais de la télémétrie

  const vivant = stats.live
    ? "sonde wg-mini : en ligne"
    : "sonde wg-mini : reprise en cours (les comptes cloud restent servis)";
  return (
    <section className="mkl-wrap" aria-label="Transparence en direct">
      <Reveal>
        <div className="rounded-3xl border border-emerald-200/70 bg-gradient-to-b from-emerald-50/80 to-white p-6 shadow-sm sm:p-8">
          <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
            <span className="mkl-pulse" aria-hidden="true" />
            <h2 className="text-lg font-bold tracking-tight text-slate-900">
              Le tunnel, en direct
            </h2>
            <span className="rounded-full border border-emerald-200 bg-emerald-100/60 px-2.5 py-0.5 text-[11px] font-semibold text-emerald-800">
              chiffres réels, base de production
            </span>
          </div>
          <div className="mt-5 grid grid-cols-2 gap-3 sm:grid-cols-4">
            <Stat icon={<ShieldCheck className="size-4" aria-hidden />} value={String(stats.activePeers)} label="accès VPN actifs (clients vendus, conf servie)" />
            <Stat icon={<Activity className="size-4" aria-hidden />} value={String(stats.handshakes24h)} label="tunnels vivants (handshake dans les 24 h)" />
            <Stat icon={<Router className="size-4" aria-hidden />} value={String(stats.routerTunnels)} label="réseaux de gérants supervisés (tunnels routeurs)" />
            <Stat icon={<Globe2 className="size-4" aria-hidden />} value={String(stats.peersOnVm)} label="peers embarqués sur le serveur (vérifié à l'instant)" />
          </div>
          <p className="mt-4 flex flex-wrap items-center gap-x-4 gap-y-1.5 text-xs text-slate-500">
            <Signal className="size-3.5 text-emerald-600" aria-hidden />
            <span>{vivant}</span>
            <span className="text-slate-400" aria-hidden>·</span>
            <span>endpoint servi : {stats.endpoint ? `${stats.endpoint}:51820` : "en configuration"}</span>
            <span className="text-slate-400" aria-hidden>·</span>
            <span>auto-cicatrisation : un accès réémbarqué seul après maintenance — il ne se perd jamais</span>
          </p>
        </div>
      </Reveal>
    </section>
  );
}

function Stat({ icon, value, label }: { icon: React.ReactNode; value: string; label: string }) {
  return (
    <div className="rounded-2xl border border-slate-200 bg-white p-4">
      <p className="flex items-center gap-1.5 text-emerald-700">
        {icon}
        <span className="text-2xl font-bold tabular-nums text-slate-900">{value}</span>
      </p>
      <p className="mt-1 text-xs leading-relaxed text-slate-600">{label}</p>
    </div>
  );
}
