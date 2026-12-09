'use client'

import type { WlanAPDetail } from '../../types/network-tables.types'
import { formatSecondsDuration } from './networkTableHelpers'

export interface WlanApRadioPanelProps {
  ap: WlanAPDetail
}

export function WlanApRadioPanel({ ap }: WlanApRadioPanelProps) {
  return (
    <div className="space-y-3 bg-surface-2/50 px-4 py-3">
      <div className="grid grid-cols-2 gap-2 text-xs sm:grid-cols-3 lg:grid-cols-5">
        <div className="rounded-lg border border-border bg-card px-2.5 py-1.5">
          <div className="text-[11px] text-muted-foreground">序列号 (SN)</div>
          <div className="mt-0.5 font-mono text-foreground">{ap.serial_number || '—'}</div>
        </div>
        <div className="rounded-lg border border-border bg-card px-2.5 py-1.5">
          <div className="text-[11px] text-muted-foreground">AP 软件版本</div>
          <div className="mt-0.5 font-mono text-foreground">{ap.software_version || '—'}</div>
        </div>
        <div className="rounded-lg border border-border bg-card px-2.5 py-1.5">
          <div className="text-[11px] text-muted-foreground">所属 AP 组</div>
          <div className="mt-0.5 text-foreground">{ap.ap_group || '—'}</div>
        </div>
        <div className="rounded-lg border border-border bg-card px-2.5 py-1.5">
          <div className="text-[11px] text-muted-foreground">本次在线时长</div>
          <div className="mt-0.5 tabular-nums text-foreground">
            {formatSecondsDuration(ap.online_time_sec)}
          </div>
        </div>
        <div className="rounded-lg border border-border bg-card px-2.5 py-1.5">
          <div className="text-[11px] text-muted-foreground">累计运行时长</div>
          <div className="mt-0.5 tabular-nums text-foreground">
            {formatSecondsDuration(ap.run_time_sec)}
          </div>
        </div>
      </div>

      <div className="overflow-hidden rounded-lg border border-border bg-card">
        <div className="border-b border-border bg-surface-2 px-3 py-1.5 text-xs font-medium text-foreground">
          射频与空口详情（{ap.radios.length} 个射频）
        </div>
        {ap.radios.length === 0 ? (
          <div className="px-3 py-4 text-center text-xs text-muted-foreground">
            该 AP 暂无上报射频表项
          </div>
        ) : (
          <div className="overflow-x-auto">
            <table className="w-full border-collapse text-left text-xs">
              <thead>
                <tr className="h-8 border-b border-border bg-surface-2/60 text-muted-foreground">
                  <th className="px-2.5 font-medium">射频 ID</th>
                  <th className="px-2.5 font-medium">频段</th>
                  <th className="px-2.5 font-medium">状态</th>
                  <th className="px-2.5 font-medium">工作信道 / 频宽</th>
                  <th className="px-2.5 font-medium">工作模式</th>
                  <th className="px-2.5 text-right font-medium">在线终端</th>
                  <th className="px-2.5 text-right font-medium">信道利用率</th>
                  <th className="px-2.5 text-right font-medium">信道空闲率</th>
                  <th className="px-2.5 text-right font-medium">底噪</th>
                  <th className="px-2.5 text-right font-medium">平均信号</th>
                </tr>
              </thead>
              <tbody>
                {ap.radios.map((radio) => (
                  <tr
                    key={`${ap.mac_address}-r-${radio.radio_id}`}
                    className="h-8 border-b border-border/50 last:border-b-0"
                  >
                    <td className="px-2.5 font-mono tabular-nums text-foreground">
                      Radio {radio.radio_id}
                    </td>
                    <td className="px-2.5 text-foreground">{radio.freq_band}</td>
                    <td className="px-2.5">
                      <span
                        className={`inline-flex rounded px-1.5 py-0.5 text-[11px] font-medium ${
                          radio.run_state === 'up'
                            ? 'bg-success-soft text-success-soft-foreground'
                            : radio.run_state === 'down'
                              ? 'bg-danger-soft text-danger-soft-foreground'
                              : 'bg-surface-2 text-muted-foreground'
                        }`}
                      >
                        {radio.run_state === 'up'
                          ? 'Up'
                          : radio.run_state === 'down'
                            ? 'Down'
                            : '未知'}
                      </span>
                    </td>
                    <td className="px-2.5 font-mono tabular-nums text-foreground">
                      {radio.channel !== undefined ? `CH ${radio.channel}` : '—'}
                      {radio.bandwidth ? ` / ${radio.bandwidth}` : ''}
                    </td>
                    <td className="px-2.5 text-muted-foreground">{radio.work_mode || '—'}</td>
                    <td className="px-2.5 text-right font-medium tabular-nums text-foreground">
                      {radio.online_sta_count}
                    </td>
                    <td className="px-2.5 text-right tabular-nums text-foreground">
                      {radio.channel_utilization !== undefined ? `${radio.channel_utilization}%` : '—'}
                    </td>
                    <td className="px-2.5 text-right tabular-nums text-foreground">
                      {radio.channel_free_rate !== undefined ? `${radio.channel_free_rate}%` : '—'}
                    </td>
                    <td className="px-2.5 text-right font-mono tabular-nums text-muted-foreground">
                      {radio.noise_dbm !== undefined ? `${radio.noise_dbm} dBm` : '—'}
                    </td>
                    <td className="px-2.5 text-right font-mono tabular-nums text-muted-foreground">
                      {radio.avg_signal_dbm !== undefined ? `${radio.avg_signal_dbm} dBm` : '—'}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>
    </div>
  )
}
