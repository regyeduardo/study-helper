# Falta

- [x] Idiomas: cards de ler
- [x] Idiomas: contexto no fim e progresso completo
- [x] Idiomas: repetição por card (FSRS, como no Anki) e cards aproveitados entre textos (spec 004, entrega G)
- [x] Idiomas: no Drive e no Local, para quem não usa a estrutura do app (spec 004, entrega H)
- [x] Idiomas: "Reportar" o card no Drive e no Local, e as três revisões de design da entrega H
- [x] Backend: trazer a biblioteca para a conta, cache sem internet, busca
- [x] Backend - Desempenho de maneira geral. O app está muito lento para praticamente TODAS as operaç~oes que ele propõe. Quero uma pesquisa profunda e uma mellhoria de desempenho geral (spec 007, história 1: pesquisa em `specs/007-desempenho-gerar-compartilhar/pesquisa-desempenho.md`; no computador, mover caiu de 5,07 s para 442 ms, apagar de 4,69 s para 427 ms, abrir a pasta de 1.000 notas de 1,22 s para 273 ms e renomear de 868 ms para 149 ms)
- [x] Backend: gerar na conta e gravação leve (spec 007, histórias 2 e 3: gerações rodam no servidor com o Chromium e chegam aos outros aparelhos; gravação VP9 até 300 kb/s, cerca de 66 MB por hora nos slides)
- [x] Backend: compartilhar ao vivo e espaço usado (spec 007, histórias 4 e 5: link ao vivo da nota guardada no App; Armazenamento mostra o espaço do App e do Drive, com "Liberar espaço")
- [x] Feedback em toda espera: dizer o que está acontecendo, quanto já foi e quando termina (ex.: "Ainda está gerando, sem travar: 5 dos 6 pedaços já saíram) (spec 007, história 6: todas as esperas da lista dizem o que é, quanto já foi e a hora prevista)
- [x] Compartilhamento pra quem usa o app completo. Com opção de colocar prazo (1 dia, 3 dias, 7 dias) ou permamente (spec 007, história 4: prazo escolhido em Compartilhar; link vencido avisa, no app e na página do link)
- [ ] Backend [grpc ou ws, qual melhor?]-> Stream das gerações para o usuário não ficar esperando completar 100% mas podendo ir acompanhando e consulindo o que está pronto
- [ ] Backend/Frontend - Maneira de sempre baixar sem interrupções as transcrições do youtube via backend ou usar o frontend do usuário em background para baixar
- [ ] Celular (iPhone) e login Google no iPhone
- [VerificarSeViavel] Painel durante a gravação: contexto e quem fala. Uma espécie opencv que o usuário iria interagindo a partir dos quadrados que iria surgindo (o que o opencv iria detectando), com os falantes de coisas relevantes como uma tela específica, um tópico de uma planilha ou algo assim
- [ ] Idiomas: falar com prova de pronúncia
- [ ] Idiomas: tutora de voz. Quando ativo o tutor vai cionversando com o usuário como se fosse uma conversa e ele vai perguntando sobre os cards e o usuário precisa conversar corretamente (neste caso nào tem alternativas). Como se fosse numa aula mesmo, o usuário vai pedindo dicas e o tutor vai "forçando" o usuario a aprender fazendo responder em ingles, perguntando emn ingles de vez em quando (aquilo que foi discutido quando o usuario já aprendeu a estrutura) 
- [IGNORE] Igual no notion, criar um espação para usar e ir criando pastas ou jogar as notas direto no espaço. Substituiria a biblioteca