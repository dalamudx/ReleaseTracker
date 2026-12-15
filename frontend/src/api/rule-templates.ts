import { apiClient } from './client'

export interface Rules {
    include_pattern: string
    exclude_pattern: string
    samples: string[]
}
export interface RuleTemplate {
    pattern: string
    samples: string[]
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

export function sampleTags(text: string) {
    return text.split(/\r?\n/).map(v => v.trim()).filter(Boolean)
}

const endpoint = '/api/rule-templates'
export const testRules = (rules: Rules) => apiClient.post<{ results: RuleResult[] }>(`${endpoint}/test`, rules).then(r => r.data)
export async function listTemplates() {
    const { data } = await apiClient.get<{ items: RuleTemplate[] }>(endpoint)
    if (data.items.some(item => typeof item.pattern !== 'string')) throw new Error('Incompatible rule template format')
    return data.items
}
export function saveTemplate({ id, ...fields }: RuleTemplate) {
    return id == null ? apiClient.post<RuleTemplate>(endpoint, fields) : apiClient.put<RuleTemplate>(`${endpoint}/${id}`, fields)
}
export const deleteTemplate = (id: number) => apiClient.delete(`${endpoint}/${id}`)
