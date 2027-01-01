import type {ClusterAutoscalerPolicy} from './components/ClusterAutoscalers'

export const defaultClusterAutoscaler:ClusterAutoscalerPolicy={id:'pending-pods-default',name:'Pending Pods (Default)',kind:'pending-pods',parameters:{},createdAt:'',updatedAt:''}
export function availableClusterAutoscalers(items:ClusterAutoscalerPolicy[]){
 return [defaultClusterAutoscaler,...items.filter(policy=>policy.id!==defaultClusterAutoscaler.id)]
}
