"use client";

// dns-live-stats.tsx — N°369 — LA TRANSPARENCE VIVANTE de la vitrine /dns :
// les compteurs RÉELS du bouclier (source : /api/public/dns/stats, chiffres
// lus dans la base — doctrine « aucun faux chiffre » : jamais un nombre de
// marketing). Un domaine bloqué = un piège d'hameçonnage ou de pub adulte
// évité AVANT chargement sur les appareils protégés : c'est la preuve de
// service rendue, visible de tous (parents, journalistes, CERT, banques).
//
// Tolérant par design : stats injoignables → le bloc se retire sans erreur
// visible (la vitrine ne dépend JAMAIS d'un service auxiliaire).

import { useEffect, useState } from "react";
import { ShieldCheck, ShieldAlert, Globe2, Signal } from "lucide-react";
import { Reveal } from "@/components/landing/reveal";

type DnsStats = {
  activeProfiles: number;
  blocks30d: number;
  threatDomains: number;
  adultDomains: number;
  gamblingDomains: number;
  channels: { doh: boolean; dot: boolean; udp53: boolean };
  generatedAt: string;
};

const fmt = (n: number): string =>
  n >= 100000 ? `${Math.round(n / 1000)} k` : n >= 1000 ? `${(n / 1000).toFixed(1).replace(".", ",")} k` : `${n}`;

export function DnsLiveStats({ apiBase }: { apiBase: string }) {
  const [stats, setStats] = useState<DnsStats | null>(null);
  const [ok, setOk] = useState(false);

  useEffect(() => {
    let live = true;
    fetch(`${apiBase}/api/public/dns/stats`, { headers: { Accept: "application/json" } })
      .then((r) => (r.ok ? r.json() : Promise.reject(new Error("statut " + r.status))))
      .then((d: DnsStats) => {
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

  const canal = (on: boolean) => (on ? "actif" : "off");
  return (
    <section className="mkl-wrap" aria-label="Transparence en direct">
      <Reveal>
        <div className="rounded-3xl border border-emerald-200/70 bg-gradient-to-b from-emerald-50/80 to-white p-6 shadow-sm sm:p-8">
          <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
            <span className="mkl-pulse" aria-hidden="true" />
            <h2 className="text-lg font-bold tracking-tight text-slate-900">
              Le bouclier, en direct
            </h2>
            <span className="rounded-full border border-emerald-200 bg-emerald-100/60 px-2.5 py-0.5 text-[11px] font-semibold text-emerald-800">
              chiffres réels, base de production
            </span>
          </div>
          <div className="mt-5 grid grid-cols-2 gap-3 sm:grid-cols-4">
            <Stat icon={<Globe2 className="size-4" aria-hidden />} value={fmt(stats.threatDomains)} label="domaines de menaces bloqués (phishing, malware)" />
            <Stat icon={<ShieldAlert className="size-4" aria-hidden />} value={fmt(stats.adultDomains)} label="domaines adulte écartés (contrôle parental)" />
            <Stat icon={<ShieldCheck className="size-4" aria-hidden />} value={fmt(stats.activeProfiles)} label="profils de protection actifs" />
            <Stat icon={<ShieldAlert className="size-4" aria-hidden />} value={fmt(stats.blocks30d)} label="blocages enregistrés (30 jours)" />
          </div>
          <p className="mt-4 flex flex-wrap items-center gap-x-4 gap-y-1.5 text-xs text-slate-500">
            <Signal className="size-3.5 text-emerald-600" aria-hidden />
            <span>Canaux de résolution : navigateur (DoH) {canal(stats.channels?.doh)}, Android/Apple (DoT) {canal(stats.channels?.dot)}, box maison (DNS classique) {canal(stats.channels?.udp53)}</span>
            <span className="text-slate-400" aria-hidden>·</span>
            <span>majoré chaque 6 h des listes URLhaus/OpenPhish et communautaires</span>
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
