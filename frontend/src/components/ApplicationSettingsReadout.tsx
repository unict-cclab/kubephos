import {ProxyResourceDefaults} from './ProxyResourceDefaults'
import {IstioInjectionReadout} from './IstioInjectionEditor'
import {useState} from 'react'
import type {ReactNode} from 'react'
import type {Application,ExperimentConfiguration,PodToleration,Session} from '../types'
import {describeNodeSelector,describeTolerations} from './PlacementFields'
import {applicationSettingsSchema} from './applicationSettings'
import {hasConfigurableFields} from './SchemaFields'
import {FormTabs} from './FormTabs'
import {InputData} from './InputData'
import {ReadoutTable} from './ReadoutTable'
import {PlacementReadout} from './ApplicationPlacementEditor'

// Waypoint size as saved; empty fields run with Istio's defaults.
function waypointRows(settings: Record<string, unknown> = {}): string[][] {
 const value = (field: string) => settings[field] === undefined || settings[field] === '' ? 'Istio default' : String(settings[field])
 const overrides = Object.entries((settings.serviceOverrides ?? {}) as Record<string, boolean>)
 return [
  ['Waypoint replicas', settings.replicas === undefined ? '1 (Istio default)' : String(settings.replicas)],
  ['CPU request per replica', value('cpuRequest')], ['CPU limit per replica', value('cpuLimit')], ['Memory request per replica', value('memoryRequest')], ['Memory limit per replica', value('memoryLimit')],
  ['Node selector', describeNodeSelector(settings.nodeSelector as Record<string, string> | undefined)],
  ['Tolerations', describeTolerations(settings.tolerations as PodToleration[] | undefined)],
  ['Every service uses the waypoint', settings.allServices === false ? 'No' : 'Yes'],
  ...overrides.map(([id, use]) => [id, use ? 'Uses the waypoint' : 'Bypasses the waypoint']),
 ]
}

export function ResourceSettingsReadout({value={},label='Resources',defaults,fallback='—'}:{defaults?:ReactNode;value?:Record<string,unknown>;label?:string;fallback?:string}) {
 const [section,setSection]=useState('common')
 const rows=(settings:Record<string,unknown>,common:Record<string,unknown>={})=>['CPU','Memory'].map(name=>[name,...['Request','Limit'].map(kind=>String(settings[`${name.toLowerCase()}${kind}`]??common[`${name.toLowerCase()}${kind}`]??fallback))])
 const overrides=value.resourceOverrides&&typeof value.resourceOverrides==='object'?value.resourceOverrides as Record<string,Record<string,unknown>>:{}
 return <FormTabs selectedId={section} onSelect={setSection} label={`${label} settings`} items={[
 {id:'common',title:'Common settings',content:<ReadoutTable label={label} data={{headers:['Resource','Request','Limit'],rows:rows(value)}}/>},
 {id:'services',title:'Service overrides',content:Object.keys(overrides).length?<FormTabs label={`${label} overrides`} items={Object.entries(overrides).map(([id,settings])=>({id,title:id,content:<ReadoutTable label={`${id} ${label.toLowerCase()}`} data={{headers:['Resource','Request','Limit'],rows:rows(settings,value)}}/>}))}/>:<ReadoutTable label="Service overrides" data={{headers:['Field','Value'],rows:[['Service overrides','None']]}}/>},...(defaults?[{id:'defaults',title:'Defaults',content:section==='defaults'?defaults:null}]:[])
 ]}/>

}

export function ApplicationSettingsReadout({application,item,session,networking,topology,deploymentId}:{deploymentId?:string;application?:Application;item:ExperimentConfiguration;session?:Session;networking?:string;topology?:ReactNode}) {
 const schema=application?.descriptor.spec?.valuesSchema??{type:'object'}
 const values={...application?.descriptor.spec?.defaults,...item.definition.applicationValues}
 const parameters=applicationSettingsSchema(schema,false)
 const resources=applicationSettingsSchema(schema,true)
 const replicaOverrides=values.replicaOverrides&&typeof values.replicaOverrides==='object'?values.replicaOverrides as Record<string,unknown>:{}
 const replicas=Boolean(schema.properties?.initialReplicas)
 const tcp=Boolean(application?.descriptor.spec?.interface?.endpoints?.length)&&application!.descriptor.spec!.interface!.endpoints!.every(endpoint=>endpoint.protocol==='tcp')
 const istio=networking!=='cilium'&&(item.definition.istioInjection??!tcp)
 const parameterValues=Object.fromEntries(Object.entries(values).filter(([name])=>!['initialReplicas','replicaOverrides','packageResources','cpuRequest','cpuLimit','memoryRequest','memoryLimit','resourceOverrides'].includes(name)))
 return <FormTabs label="Application settings" items={[
 ...(hasConfigurableFields(parameters,values)||!replicas?[{id:'parameters',title:'Parameters',content:<InputData value={{...parameterValues,...(!replicas?{podDisruptionBudgetMinAvailable:item.definition.podDisruptionBudgetMinAvailable??(tcp?0:1)}:{})}} schema={parameters}/>}]:[]),
 ...(replicas?[{id:'replicas',title:'Replicas',content:<div className="form-stack"><InputData value={{initialReplicas:values.initialReplicas??1,podDisruptionBudgetMinAvailable:item.definition.podDisruptionBudgetMinAvailable??(tcp?0:1)}}/>{Object.keys(replicaOverrides).length>0&&<ReadoutTable label="Initial replicas by service" data={{headers:['Service','Initial replicas'],rows:Object.entries(replicaOverrides).map(([id,value])=>[id,String(value)])}}/>}</div>}]:[]),
 ...(Object.keys(resources.properties??{}).length?[{id:'resources',title:'Resources',content:resources.properties?.packageResources?<div className="form-stack"><ReadoutTable label="Resource defaults" data={{headers:['Field','Value'],rows:[['Use recommended requests and limits',values.packageResources===true?'Yes':'No']]}}/><ResourceSettingsReadout value={values} fallback={values.packageResources===true?'Recommended':'—'}/></div>:<ResourceSettingsReadout value={values}/>}]:[]),
 ...(topology?[{id:'topology',title:'Topology',content:topology}]:[]),
 {id:'placement',title:'Placement',content:<PlacementReadout deploymentId={deploymentId} networking={networking} value={item.definition.applicationPlacement} application={application} session={session} values={item.definition.applicationValues}/>},
 {id:'istio',title:'Istio',content:item.definition.istioDataPlane==='ambient'?<ReadoutTable label="Istio settings" data={{headers:['Field','Value'],rows:[['Use Istio','Yes'],['Data plane','Ambient (whole namespace)'],...waypointRows(item.definition.istioWaypoint)]}}/>:!istio&&!Object.values(item.definition.istioInjectionOverrides??{}).some(Boolean)?<ReadoutTable label="Istio settings" data={{headers:['Field','Value'],rows:[['Use Istio',networking==='cilium'?'No (Cilium networking)':'No']]}}/>:<FormTabs label="Istio settings" items={[{id:'injection',title:'Injection',content:<IstioInjectionReadout enabled={istio} overrides={item.definition.istioInjectionOverrides}/>},{id:'proxy-resources',title:'Proxy resources',content:<ResourceSettingsReadout defaults={<ProxyResourceDefaults clusterId={item.clusterResourceId} session={session} disabled={networking==='cilium'}/>} label="Proxy resources" value={item.definition.istioProxyResources}/>}]}/>}
 ]}/>
}
