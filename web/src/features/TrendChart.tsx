import { BarChart } from '@mantine/charts';
import type { Summary } from '../api/summary';

export default function TrendChart({ buckets }: Readonly<{buckets: Summary['buckets']}>) {
  return <BarChart h={220} data={buckets.map(item => ({...item, label:item.start.slice(5,16).replace('T',' ')}))}
    dataKey="label" series={[{name:'count',label:'Observations',color:'indigo.5'}]}
    maxBarWidth={48} yAxisProps={{allowDecimals:false}} withTooltip={false} withLegend={false} barProps={{isAnimationActive:false}} role="img" aria-label="Observations over time, UTC" barChartProps={{accessibilityLayer:false}}/>;
}
