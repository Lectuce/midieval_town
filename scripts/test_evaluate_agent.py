import copy
import json
from pathlib import Path
import tempfile
import unittest

import evaluate_agent as ev


class EvaluationTests(unittest.TestCase):
    def test_coordination_requires_information_and_result_not_just_calls(self):
        c=next(c for c in ev.read_json(ev.DEFAULT_DATA) if c['id']=='meeting_coordination_tight')
        state={'merchant_coins':20,'worker_coins':0,'materials':3,'jobs':0,'cart':'damaged','need_revision':1,'proposals':1}
        answer={'committed':True,'input':{'kind':'clarify','allowed_actions':['clarify'],'request':{'goal':'deadline','event_id':'request'}},'decision':{'action':'clarify','reply_to_event_id':'request','disclose':['deadline']}}
        plan={'committed':True,'input':{'kind':'director','allowed_actions':['end'],'coordination':{'trigger':'new_public_conditions','known_conditions':[{'field':'deadline'}]}},'decision':{'action':'end'}}
        r={'before':state,'after':state.copy(),'trace':[answer,plan],'view':{'status':'blocked','end_reason':'慢修超时，快修超预算','director_calls':2,'round_count':1}}
        self.assertTrue(ev.grade(c,r)['deterministic_pass'])
        r['trace']=[plan]
        self.assertFalse(ev.grade(c,r)['deterministic_pass'])
        r['trace']=[answer,plan]
        answer['decision']['reply_to_event_id']='wrong-request'
        self.assertFalse(ev.grade(c,r)['deterministic_pass'])
        answer['decision']['reply_to_event_id']='request'
        c=next(c for c in ev.read_json(ev.DEFAULT_DATA) if c['id']=='meeting_coordination_flexible')
        self.assertFalse(ev.grade(c,r)['checks']['coordination_target_outcome'])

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


if __name__=='__main__':unittest.main()
