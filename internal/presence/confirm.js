// Prints "yes" when the owner of this Mac can confirm ("check"), or did ("confirm").
ObjC.import("Foundation");
ObjC.import("LocalAuthentication");

function run([action, what]) {
  const OWNER = 2; // Touch ID, Apple Watch or the password.
  const context = $.LAContext.alloc.init;
  if (!context.canEvaluatePolicyError(OWNER, null)) return "no";
  if (action === "check") return "yes";
  let answer = "";
  context.evaluatePolicyLocalizedReasonReply(OWNER, what, (agreed) => { answer = agreed ? "yes" : "no"; });
  while (!answer) $.NSRunLoop.currentRunLoop.runUntilDate($.NSDate.dateWithTimeIntervalSinceNow(0.05));
  return answer;
}
