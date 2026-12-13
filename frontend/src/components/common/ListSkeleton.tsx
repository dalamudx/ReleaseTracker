import { useTranslation } from "react-i18next"
import { Skeleton } from "@/components/ui/skeleton"

export function ListSkeleton() {
    const { t } = useTranslation()
    return (
        <div role="status" className="space-y-5 px-3 py-4">
            <span className="sr-only">{t("common.loading")}</span>
            {[0, 1, 2].map(row => (
                <div key={row} className="flex items-center gap-6">
                    <Skeleton className="h-4 w-1/3" />
                    <Skeleton className="h-4 w-1/5" />
                    <Skeleton className="ml-auto h-6 w-12" />
                </div>
            ))}
        </div>
    )
}
