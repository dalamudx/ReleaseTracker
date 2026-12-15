import { apiClient } from './client'

export interface Rules {
    include_pattern: string
    exclude_pattern: string
    samples: string[]
}
export interface RuleTemplate extends Rules {
    id?: number
    name: string
    description: string
}
export interface RuleResult {
    tag: string
    matched: boolean
    reason?: string
    version?: string
    revision?: string
}

const endpoint = '/api/rule-templates'
export const testRules = (rules: Rules) => apiClient.post<{ results: RuleResult[] }>(`${endpoint}/test`, rules).then(r => r.data)
export const listTemplates = () => apiClient.get<{ items: RuleTemplate[] }>(endpoint).then(r => r.data.items)
export function saveTemplate({ id, ...fields }: RuleTemplate) {
    return id == null ? apiClient.post<RuleTemplate>(endpoint, fields) : apiClient.put<RuleTemplate>(`${endpoint}/${id}`, fields)
}
export const deleteTemplate = (id: number) => apiClient.delete(`${endpoint}/${id}`)
