package main

// Independent test world, derived from discussion_progress_test.go.
const fixtureSQL = `
	INSERT INTO worlds VALUES ('w','1348-05-01T08:00:00Z',1);
	INSERT INTO scenes VALUES ('w','town','Town');
	INSERT INTO players VALUES ('w','player','Henry','town','active',0,0,0,1);
	INSERT INTO npcs VALUES ('w','merchant','Martin','merchant','p','b','town','attending_meeting',0,0,0,1);
	INSERT INTO npcs VALUES ('w','blacksmith','Roland','blacksmith','p','b','town','attending_meeting',0,0,0,1);
	INSERT INTO carts VALUES ('w','abandoned_cart','town',0,0,0,'damaged',100,1);
	INSERT INTO repair_needs VALUES ('w','abandoned_cart','merchant','运输铁矿','1348-05-01T12:00:00Z','preferred',4,10,'cost','initial',1);
	INSERT INTO npc_inventory VALUES ('w','merchant','coin',20,1),('w','blacksmith','coin',0,1),('w','blacksmith','repair_material',3,1);
	INSERT INTO repair_proposals (world_id,id,cart_id,payer_npc_id,worker_npc_id,price_coins,material_count,duration_minutes,worker_confirmed,revision,method_id,method_revision,need_revision)
	VALUES ('w','p','abandoned_cart','merchant','blacksmith',5,3,60,1,2,'replace_parts',1,1);
	INSERT INTO negotiations (world_id,id,player_id,cart_id,request_id,initial_proposal_id,initial_proposal_revision,current_proposal_id,current_proposal_revision,status)
	VALUES ('w','n','player','abandoned_cart','r','p',2,'p',2,'discussing');
	INSERT INTO negotiation_participants VALUES ('w','n','merchant','accepted','arrived'),('w','n','blacksmith','accepted','arrived');
	INSERT INTO npc_move_jobs (world_id,id,negotiation_id,npc_id,route_id,route_json,scene_id,floor,speed,started_game_time,previous_activity,expected_npc_revision,status)
	VALUES ('w','jm','n','merchant','r','[{"x":0,"y":0}]','town',0,24,'1348-05-01T08:00:00Z','idle',1,'arrived'),
	('w','jb','n','blacksmith','r','[{"x":0,"y":0}]','town',0,24,'1348-05-01T08:00:00Z','idle',1,'arrived');
	
UPDATE repair_proposals SET worker_execution_authorized=1 WHERE id='p';
`
