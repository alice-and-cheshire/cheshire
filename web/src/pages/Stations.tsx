import { Empty, ErrorBox, RelTime } from "../components/common";
import { AnnounceCard, HubCard, SpotifyCard } from "../components/HubCards";
import { StationCard } from "../components/StationCard";
import { useApp } from "../context";
import { plural } from "../lib/format";

export function StationsPage() {
  const { overview, error, loading, refresh, stations, stationName } = useApp();
  const online = stations.filter((s) => s.online !== false).length;
  return (
    <div className="page">
      <div className="page-heading">
        <div>
          <h1>Станции</h1>
          {overview && (
            <p className="muted small">
              {online} из {stations.length} {plural(stations.length, ["станции", "станций", "станций"])} в сети · снимок <RelTime at={overview.at} />
            </p>
          )}
        </div>
      </div>
      {!overview && error && <ErrorBox error={error} onRetry={refresh} />}
      {!overview && loading && <Empty>Загружаю состояние станций…</Empty>}
      {overview && stations.length === 0 && <Empty>В реестре хаба нет станций (CHESHIRE_STATIONS).</Empty>}
      <div className="station-grid">
        {stations.map((st) => (
          <StationCard
            key={st.device_id}
            station={st}
            bundleVersion={overview?.hub?.bundle_version}
            stream={overview?.spotify?.streams?.find((x) => x.device_id === st.device_id)}
            onChanged={refresh}
          />
        ))}
      </div>
      {overview && (
        <div className="lower-grid">
          <AnnounceCard stations={stations} />
          <SpotifyCard spotify={overview.spotify} stationName={stationName} />
          {overview.hub && <HubCard hub={overview.hub} />}
        </div>
      )}
    </div>
  );
}
