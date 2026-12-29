#!/bin/bash
echo $$ > /tmp/qa-final48/load.pid
cd /tmp/qa-final48/bin
while true; do
  ./app.test -test.run '^(TestNewSessionAppliesLoginProfile|TestSwitchedSessionEdit|TestSwitchedSessionStructuredEdit|TestSwitchedSessionEditApprovalBoundToDigest|TestSwitchedSessionPreview|TestSwitchedSessionTransferSync|TestSwitchedSessionTransferRequiresVerifiedLayer|TestSwitchedSessionTransferAsyncPauseResume|TestSwitchedSessionTransferAsyncCleanup|TestSwitchedSessionCloseoutLayerExit|TestSwitchedSessionCloseoutReconnect|TestSwitchedSessionCloseoutCancel|TestSessionAsyncRelay)$' -test.count=5 -test.timeout=900s >> /tmp/qa-final48/load/app-loop.log 2>&1
  ./login.test -test.run '^TestRunSwitchesUserWithPasswordAndMFA$' -test.count=20 -test.timeout=600s >> /tmp/qa-final48/load/login-loop.log 2>&1
  ./session.test -test.count=1 -test.timeout=900s >> /tmp/qa-final48/load/session-loop.log 2>&1
done
