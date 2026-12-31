import { createRouter, createWebHistory } from 'vue-router'

/**
 * 路由（T-P1-15；u1-submit.md §2 与任务卡一致）：
 * - `/`：U1 提交页 AnalyzeSubmitView
 * - `/analyses/:analysisId`：分析进度（queued/analyzing/failed）与 U2 审查台（ready）
 * - `/analyses/:analysisId/plan`：U2 计划审查页（同一视图，显式 plan 路径）
 * 全部页面懒加载；404 兜底。
 */
export const router = createRouter({
  history: createWebHistory(),
  routes: [
    {
      path: '/',
      name: 'analyze-submit',
      component: () => import('../views/AnalyzeSubmitView.vue'),
      meta: { title: '提交站点' },
    },
    {
      path: '/analyses/:analysisId',
      name: 'analysis',
      component: () => import('../views/AnalysisView.vue'),
      props: true,
      meta: { title: '分析' },
    },
    {
      path: '/analyses/:analysisId/plan',
      name: 'analysis-plan',
      component: () => import('../views/PlanReviewView.vue'),
      props: true,
      meta: { title: '计划审查' },
    },
    {
      path: '/:pathMatch(.*)*',
      name: 'not-found',
      component: () => import('../views/NotFoundView.vue'),
      meta: { title: '未找到' },
    },
  ],
  scrollBehavior: (_to, _from, saved) => saved ?? { top: 0 },
})

router.afterEach((to) => {
  const title = to.meta.title
  document.title =
    typeof title === 'string' && title ? `${title} · CrawlerService` : 'CrawlerService 控制台'
})
