package org.musiccore.android

import org.junit.Assert.*
import org.junit.Test

class DownloadPolicyTest {
    private fun plan(id:String,status:String="pending",automatic:Boolean=false,last:Long=0,retryAt:Long=0)=
        DownloadPolicy.Plan(id,status,automatic,1,retryAt,last)
    @Test fun failedLargePlanCannotBlockOtherPlans() {
        val queue=listOf(plan("large",status="retry_wait",last=100,retryAt=1000),plan("small",last=0))
        assertEquals(listOf("small"),DownloadPolicy.eligible(queue,false,200).map {it.id})
        assertEquals(listOf("small","large"),DownloadPolicy.eligible(queue,false,1000).map {it.id})
    }
    @Test fun successfulBatchRotatesToPreviouslyUnservedLists() {
        val queue=(0..49).map {plan("list-$it",last=if(it<8) 100 else 0)}
        assertTrue(DownloadPolicy.eligible(queue,false,200).take(8).all {it.lastAttempt==0L})
    }
    @Test fun manualRetryCanRecoverPermanentFailure() {
        val queue=listOf(plan("blocked","blocked"),plan("auth","auth_required"),plan("wait","retry_wait",retryAt=99999))
        assertTrue(DownloadPolicy.eligible(queue,false,0).isEmpty())
        assertEquals(3,DownloadPolicy.eligible(queue,true,0).size)
    }
    @Test fun completedStaticPlanStaysUntouchedButAutomaticPlanRefreshes() {
        val queue=listOf(plan("static","ready"),plan("auto","ready",true))
        assertEquals(listOf("auto"),DownloadPolicy.eligible(queue,false,0).map {it.id})
    }
    @Test fun failureCategoriesPreserveAuthorizationAndRetryTransientFailures() {
        for(status in listOf(null,408,429,500,503)) assertEquals(DownloadPolicy.Action.RETRY,DownloadPolicy.failure(status))
        assertEquals(DownloadPolicy.Action.AUTH,DownloadPolicy.failure(401))
        for(status in listOf(400,403,404,409,422)) assertEquals(DownloadPolicy.Action.BLOCK,DownloadPolicy.failure(status))
    }
    @Test fun backoffIsBoundedEvenAfterLongOutage() {
        assertEquals(30_000L,DownloadPolicy.delayMillis(1))
        assertEquals(60_000L,DownloadPolicy.delayMillis(2))
        assertEquals(1_800_000L,DownloadPolicy.delayMillis(Int.MAX_VALUE))
        assertTrue(DownloadPolicy.waiting(listOf(plan("later","retry_wait",retryAt=500)),100))
    }
    @Test fun selectedRetryBypassesOnlyItsOwnBackoffAndDoesNotWakeNeighbors() {
        val queue=listOf(plan("target","retry_wait",retryAt=1000),plan("other","retry_wait",retryAt=5000),
            plan("eligible","pending"),plan("automatic","ready",true))
        assertTrue(DownloadPolicy.eligible(queue,false,0,"target").isEmpty())
        assertEquals(listOf("target"),DownloadPolicy.eligible(queue,true,0,"target").map {it.id})
        assertEquals(listOf("target"),DownloadPolicy.eligible(queue,false,1000,"target").map {it.id})
        assertFalse(DownloadPolicy.waiting(queue,1000,"target"))
        assertTrue(DownloadPolicy.waiting(queue,1000))
        assertTrue(DownloadPolicy.eligible(queue,true,1000,"deleted").isEmpty())
        val interrupted=plan("target","updating")
        assertEquals(listOf(interrupted),DownloadPolicy.eligible(queue.filter {it.id!="target"}+interrupted,false,0,"target"))
    }
    @Test fun scopedRetrySupportsRepairAndAuthenticationButNotHealthyOrLiveDownloads() {
        for(status in listOf("pending","retry_wait","blocked","auth_required","error"))assertTrue(DownloadPolicy.canRetry(status))
        for(status in listOf("ready","updating"))assertFalse(DownloadPolicy.canRetry(status))
        val healthy=plan("healthy","ready",true)
        val repair=plan("repair","ready").copy(missingFiles=true)
        assertTrue(DownloadPolicy.eligible(listOf(healthy,repair),true,0,healthy.id).isEmpty())
        assertEquals(listOf(repair),DownloadPolicy.eligible(listOf(healthy,repair),true,0,repair.id))
        assertEquals(listOf(repair),DownloadPolicy.eligible(listOf(healthy,repair),false,0,repair.id))
    }

}
