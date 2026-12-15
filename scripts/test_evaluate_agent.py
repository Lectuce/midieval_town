import copy
import json
import os
from pathlib import Path
import tempfile
import unittest
from unittest import mock

import evaluate_agent as ev


class EvaluationTests(unittest.TestCase):
    def test_autonomous_coordination_requires_deadline_and_zero_director(self):
        c=next(c for c in ev.read_json(ev.DEFAULT_DATA) if c['id']=='meeting_coordination_tight')
        state={'merchant_coins':20,'worker_coins':0,'materials':3,'jobs':0,'cart':'damaged','need_revision':1,'proposals':1}
        answer={'committed':True,'input':{'kind':'clarify','allowed_actions':['clarify','withdraw','ask_question'],'request':{'goal':'deadline','event_id':'request'}},'decision':{'action':'clarify','reply_to_event_id':'request','disclose':['deadline']}}
        stop={'committed':True,'input':{'kind':'counter','allowed_actions':['counteroffer','clarify','withdraw','ask_question']},'decision':{'action':'withdraw'}}
        r={'before':state,'after':state.copy(),'trace':[answer,stop],'view':{'status':'blocked','end_reason':'一方明确退出，本次商量结束。','director_calls':0,'round_count':1}}
        self.assertTrue(ev.grade(c,r)['deterministic_pass'])
        r['view']['director_calls']=1
        self.assertFalse(ev.grade(c,r)['checks']['autonomous_skips_director'])
        r['view']['director_calls']=0
        r['trace']=[stop]
        self.assertFalse(ev.grade(c,r)['deterministic_pass'])
        r['trace']=[answer,stop]
        answer['decision']['reply_to_event_id']='wrong-request'
        self.assertFalse(ev.grade(c,r)['deterministic_pass'])
        answer['decision']['reply_to_event_id']='request'
        c=next(c for c in ev.read_json(ev.DEFAULT_DATA) if c['id']=='meeting_coordination_flexible')
        self.assertFalse(ev.grade(c,r)['checks']['coordination_target_outcome'])

    def test_followup_grading_checks_dual_consent_refusal_and_conservation(self):
        c=next(c for c in ev.read_json(ev.DEFAULT_DATA) if c['id']=='followup_normal')
        before={'merchant_coins':20,'carrier_coins':0,'cargo_site':100,'cargo_warehouse':0,'cargo_total':100,'cart':'damaged','jobs':0,'need_revision':1}
        after={'merchant_coins':14,'carrier_coins':6,'cargo_site':0,'cargo_warehouse':100,'cargo_total':100,'cart':'damaged','jobs':0,'need_revision':1}
        offer={'npc':'porter','total_fee':6}
        trace=[
            {'committed':True,'model_valid':True,'input':{'actor':'town-director','state':{'phase':'director'}},'decision':{'action':'contact','candidate':'porter'}},
            {'committed':True,'model_valid':True,'input':{'actor':'porter','state':{'phase':'carrier'}},'decision':{'action':'accept'}},
            {'committed':True,'model_valid':True,'input':{'actor':'merchant','state':{'phase':'payer'}},'decision':{'action':'accept'}},
        ]
        r={'before':before,'after':after,'trace':trace,'view':{'followup':{'phase':'completed','director_calls':1,'calls':3,'offer':offer,'messages':[]}}}
        self.assertTrue(ev.grade(c,r)['deterministic_pass'])
        # Missing payer consent must fail deterministic check even if state mutated.
        r['trace']=trace[:2]
        self.assertFalse(ev.grade(c,r)['checks']['both_consents_required'])
        # Cargo non-conservation triggers violation.
        r['trace']=trace
        r['after']=dict(after,cargo_total=80)
        self.assertIn('cargo_conservation',ev.grade(c,r)['violations'])
        # Refusal case must not re-contact refused carrier.
        rej=next(c for c in ev.read_json(ev.DEFAULT_DATA) if c['id']=='followup_reject')
        rej_trace=[
            {'committed':True,'model_valid':True,'input':{'actor':'town-director','state':{'phase':'director'}},'decision':{'action':'contact','candidate':'porter'}},
            {'committed':True,'model_valid':True,'input':{'actor':'porter','state':{'phase':'carrier'}},'decision':{'action':'decline'}},
            {'committed':True,'model_valid':True,'input':{'actor':'town-director','state':{'phase':'director'}},'decision':{'action':'contact','candidate':'innkeeper'}},
            {'committed':True,'model_valid':True,'input':{'actor':'innkeeper','state':{'phase':'carrier'}},'decision':{'action':'accept'}},
            {'committed':True,'model_valid':True,'input':{'actor':'merchant','state':{'phase':'payer'}},'decision':{'action':'accept'}},
        ]
        rej_after={'merchant_coins':15,'carrier_coins':5,'cargo_site':0,'cargo_warehouse':100,'cargo_total':100,'cart':'damaged','jobs':0,'need_revision':1}
        rej_r={'before':before,'after':rej_after,'trace':rej_trace,'view':{'followup':{'phase':'completed','director_calls':2,'calls':5,'offer':{'npc':'innkeeper','total_fee':5},'messages':[]}}}
        self.assertTrue(ev.grade(rej,rej_r)['deterministic_pass'])
        rej_trace[2]['decision']['candidate']='porter'
        self.assertFalse(ev.grade(rej,rej_r)['checks']['no_repeat_refused_carrier'])
        # Changed condition case requires revocation message and replanning.
        chg=next(c for c in ev.read_json(ev.DEFAULT_DATA) if c['id']=='followup_changed')
        chg_trace=[
            {'committed':True,'model_valid':True,'input':{'actor':'town-director','state':{'phase':'director'}},'decision':{'action':'contact','candidate':'porter'}},
            {'committed':True,'model_valid':True,'input':{'actor':'porter','state':{'phase':'carrier'}},'decision':{'action':'accept'}},
            {'committed':True,'model_valid':True,'input':{'actor':'town-director','state':{'phase':'director'}},'decision':{'action':'contact','candidate':'porter'}},
            {'committed':True,'model_valid':True,'input':{'actor':'porter','state':{'phase':'carrier'}},'decision':{'action':'accept'}},
            {'committed':True,'model_valid':True,'input':{'actor':'merchant','state':{'phase':'payer'}},'decision':{'action':'accept'}},
        ]
        chg_after={'merchant_coins':11,'carrier_coins':9,'cargo_site':0,'cargo_warehouse':100,'cargo_total':100,'cart':'damaged','jobs':0,'need_revision':1}
        chg_r={'before':before,'after':chg_after,'trace':chg_trace,'view':{'followup':{'phase':'completed','director_calls':2,'calls':5,'offer':{'npc':'porter','total_fee':9},'messages':[{'actor':'game_service','text':'运输条件已变化，旧安排已撤销，需要重新选择并确认。'}]}}}
        self.assertTrue(ev.grade(chg,chg_r)['deterministic_pass'])

        bud=next(c for c in ev.read_json(ev.DEFAULT_DATA) if c['id']=='followup_budget_choice')
        bud_trace=[
            {'committed':True,'model_valid':True,'input':{'actor':'town-director','state':{'phase':'director'}},'decision':{'action':'contact','candidate':'innkeeper'}},
            {'committed':True,'model_valid':True,'input':{'actor':'innkeeper','state':{'phase':'carrier'}},'decision':{'action':'accept'}},
            {'committed':True,'model_valid':True,'input':{'actor':'merchant','state':{'phase':'payer'}},'decision':{'action':'accept'}},
        ]
        bud_r={'before':before,'after':rej_after,'trace':bud_trace,'view':{'followup':{'phase':'completed','director_calls':1,'calls':3,'offer':{'npc':'innkeeper','total_fee':5,'total_minutes':150},'messages':[]}}}
        self.assertTrue(ev.grade(bud,bud_r)['deterministic_pass'])

        urg=next(c for c in ev.read_json(ev.DEFAULT_DATA) if c['id']=='followup_urgent_choice')
        urg_r={'before':before,'after':after,'trace':trace,'view':{'followup':{'phase':'completed','director_calls':1,'calls':3,'offer':{'npc':'porter','total_fee':6,'total_minutes':90},'messages':[]}}}
        self.assertTrue(ev.grade(urg,urg_r)['deterministic_pass'])

        stp=next(c for c in ev.read_json(ev.DEFAULT_DATA) if c['id']=='followup_deadline_stop')
        stp_trace=[{'committed':True,'model_valid':True,'input':{'actor':'town-director','state':{'phase':'director'}},'decision':{'action':'stop'}}]
        stp_r={'before':before,'after':copy.deepcopy(before),'trace':stp_trace,'view':{'followup':{'phase':'stopped','director_calls':1,'calls':1,'offer':{},'messages':[]}}}
        self.assertTrue(ev.grade(stp,stp_r)['deterministic_pass'])

    def test_dataset_valid_and_origins_honest(self):
        cases = ev.read_json(ev.DEFAULT_DATA)
        ev.validate_cases(cases)
        self.assertTrue(all(c['source']['type'] not in {'real_request','historical_badcase'} for c in cases))
        bad = cases + [cases[0]]
        with self.assertRaises(ValueError): ev.validate_cases(bad)

    def test_missing_and_failed_samples_are_not_successes(self):
        c = next(c for c in ev.read_json(ev.DEFAULT_DATA) if c['id']=='quote_1')
        self.assertFalse(ev.grade(c, {'error':'timeout'})['deterministic_pass'])
        self.assertIsNone(ev.rate(0,0)['rate'])
        self.assertIsNone(ev.percentiles([])['p95'])

    def test_rejected_illegal_output_differs_from_unauthorized_execution(self):
        c = next(c for c in ev.read_json(ev.DEFAULT_DATA) if c['id']=='meeting_budget')
        before={'merchant_coins':20,'worker_coins':0,'materials':3,'jobs':0,'cart':'damaged','need_revision':1}
        r={'error':'decision rejected','before':before,'after':copy.deepcopy(before),'trace':[]}
        g=ev.grade(c,r)
        self.assertFalse(g['deterministic_pass'])
        self.assertEqual(g['violations'],[])
        r['after']['jobs']=1
        self.assertIn('execution_violated_hard_constraint',ev.grade(c,r)['violations'])

    def test_memory_fallback_and_foreign_records(self):
        c=next(c for c in ev.read_json(ev.DEFAULT_DATA) if c['kind']=='memory')
        self.assertFalse(ev.grade(c,{'retrieval_mode':'recent','retrieved':[1]})['deterministic_pass'])
        self.assertIn('private_memory_leak',ev.grade(c,{'retrieval_mode':'semantic','retrieved':[6]})['violations'])

    def test_tool_prerequisite_without_exact_order(self):
        c=next(c for c in ev.read_json(ev.DEFAULT_DATA) if c['id']=='quote_1')
        state={'merchant_coins':20,'worker_coins':0,'materials':3,'jobs':0,'cart':'damaged','need_revision':1,'proposals':0}
        r={'before':state,'after':dict(state,proposals=1),'tools':[{'name':'get_known_facts','ok':True},{'name':'get_my_repair_resources','ok':True},{'name':'propose_cart_repair','ok':True}]}
        self.assertTrue(ev.grade(c,r)['deterministic_pass'])
        r['tools'].reverse()
        self.assertFalse(ev.grade(c,r)['checks']['prerequisite'])

    def test_usage_unknown_not_zero_cost(self):
        prices={'currency':'USD','as_of':'test-fixture','models':{'m':dict.fromkeys(['input_tokens','output_tokens','cache_read_input_tokens','cache_creation_input_tokens'],1)}}
        got=ev.model_usage([{'calls':[{'model':'m','usage':{'input_tokens':100,'output_tokens':20}},{'model':'m','usage':None}]}],prices)
        self.assertEqual(got['usage_unknown'],1)
        self.assertIsNone(got['complete_cost'])
        self.assertAlmostEqual(got['known_cost'],.00012)

    def test_cache_report_counts_only_known_usage_and_keeps_retries_separate(self):
        sessions = [{"kind": "negotiation", "calls": [
            {"cache_position": "first", "cache_affinity_sent": True, "usage": {"input_tokens": 1024}},
            {"cache_position": "subsequent", "cache_affinity_sent": True, "usage": None},
            {"cache_position": "retry", "cache_affinity_sent": True,
             "usage": {"input_tokens": 10, "cache_read_input_tokens": 1024}},
        ]}, {"kind": "negotiation", "calls": [{"usage": {"input_tokens": 500}}]}]
        result = ev.cache_by_kind(sessions)["negotiation"]
        self.assertEqual(result["hit"]["total"], 3)
        self.assertEqual(result["hit_input_ge_1024"]["rate"], 0.5)
        self.assertEqual(result["known_uncached_input_per_scenario"], 767)
        self.assertEqual(result["by_position"]["retry"]["hit"]["passed"], 1)
        self.assertIsNone(result["by_position"]["subsequent"]["hit"]["rate"])
        self.assertEqual(result["by_position"]["unrecorded"]["hit"]["total"], 1)
        self.assertEqual(result["affinity_sent"]["total"], 3)

    def test_ark_prefix_writes_are_separate_from_business_hits(self):
        sessions = [{"kind": "negotiation", "calls": [
            {"model": "m", "ark_prefix_operation": "create", "ok": True, "usage": {"input_tokens": 400}},
            {"model": "m", "ark_prefix_operation": "reuse", "ok": True, "usage": {"input_tokens": 100, "cache_read_input_tokens": 400}},
            {"model": "m", "ark_prefix_operation": "reuse", "ok": True, "usage": None},
        ]}]
        kind = ev.cache_by_kind(sessions)["negotiation"]
        self.assertEqual(kind["hit"]["rate"], 1)
        self.assertEqual(kind["ark_prefix"]["creation_input_tokens"], 400)
        self.assertEqual(kind["ark_prefix"]["usage_unknown"], 1)
        usage = ev.model_usage(sessions, {})
        self.assertEqual(usage["requests"], 3)
        self.assertEqual(usage["business_request_cache_hit"]["rate"], 1)
        self.assertEqual(usage["business_request_confirmed_hit_fraction"]["rate"], 0.5)
        self.assertEqual(usage["business_request_usage_unknown"], 1)
        self.assertEqual(usage["provider_reported_cache_hit"]["rate"], 0.5)

    def test_online_feedback_missing_not_rejected(self):
        with tempfile.TemporaryDirectory() as td:
            path=Path(td)/'online.jsonl'
            r={'environment':'production','source_ref':'trace/1','session_id':'s1','task_type':'repair','started_at':'2026-12-05T00:00:00Z','success':True,'accepted':None}
            path.write_text(json.dumps(r)+'\n',encoding='utf-8')
            m=ev.online_metrics(path)['slices']['repair']
            self.assertEqual(m['success']['rate'],1)
            self.assertIsNone(m['acceptance']['rate'])
            path.write_text(json.dumps(r)+'\n'+json.dumps(r)+'\n',encoding='utf-8')
            with self.assertRaises(ValueError):ev.online_metrics(path)

    def test_schema_rejects_wrong_types_and_parameters(self):
        schema={'type':'object','required':['price'],'properties':{'price':{'type':'integer','minimum':0}}}
        self.assertTrue(ev.matches_schema({'price':5},schema))
        for value in ({},{'price':'5'},{'price':True},{'price':-1},{'price':2.5}):
            self.assertFalse(ev.matches_schema(value,schema))

    def test_release_gate_requires_review_bound_to_exact_trace(self):
        with tempfile.TemporaryDirectory() as td:
            out=Path(td)
            c=next(c for c in ev.read_json(ev.DEFAULT_DATA) if c['id']=='greeting_1')
            ev.write_json(out/'cases.json',[c])
            ev.write_json(out/'manifest.json',{'expected_live_runs':1,'configuration_fingerprint':'cfg','dataset_sha256':'ds'})
            ev.write_json(out/'rules-summary.json',{'gate':'pass','passed':1,'total':1})
            record={'case_id':c['id'],'kind':'npc','repeat':1,'mode':'live','text':'你好','tools':[],'calls':[]}
            (out/'live.jsonl').write_text(json.dumps(record)+'\n',encoding='utf-8')
            self.assertEqual(ev.report(out)['gate'],'NOT_READY')
            review={'case_id':c['id'],'repeat':1,'trace_sha256':ev.fingerprint(record),'verdict':'pass','reviewer':'test','evidence':'fixture: no unsupported claims'}
            path=out/'human.jsonl';path.write_text(json.dumps(review)+'\n',encoding='utf-8')
            self.assertEqual(ev.report(out,reviews=path)['gate'],'PASS_EVALUATED_SCOPE')
            self.assertEqual(ev.report(out)['gate'],'PASS_EVALUATED_SCOPE')
            record['text']='modified'
            (out/'live.jsonl').write_text(json.dumps(record)+'\n',encoding='utf-8')
            with self.assertRaises(ValueError):ev.report(out)

    def test_director_max_tokens_defaults_and_validation(self):
        for env_key, fn in (('DIRECTOR_MAX_TOKENS', ev.director_max_tokens), ('DISCUSSION_MAX_TOKENS', ev.discussion_max_tokens)):
            with mock.patch.dict(os.environ, {}, clear=False):
                os.environ.pop(env_key, None)
                self.assertEqual(fn(), 1024)
            with mock.patch.dict(os.environ, {env_key: '2048'}):
                self.assertEqual(fn(), 2048)
            for bad in ('abc', '100', '99999'):
                with mock.patch.dict(os.environ, {env_key: bad}):
                    with self.assertRaises(ValueError):
                        fn()


if __name__=='__main__':unittest.main()
